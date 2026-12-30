package dao

import (
	"context"
	"fmt"
	"testing"

	"github.com/haierkeys/fast-note-sync-service/internal/domain"
	"github.com/haierkeys/fast-note-sync-service/internal/model"
	"github.com/haierkeys/fast-note-sync-service/pkg/util"
	"github.com/stretchr/testify/require"
)

// TestNoteRepository_ListLiveByIDBefore_SurvivesPageBetweenMutations reproduces the
// backup-walk hazard: between page 1 and page 2 an already-read row is moved to the
// recycle bin and another row's sort field (mtime / updated_timestamp) changes. With
// an offset cursor the original row 201 would be skipped; the keyset cursor on the
// immutable id must still visit every still-live note exactly once.
// TestNoteRepository_ListLiveByIDBefore_SurvivesPageBetweenMutations 复现备份遍历隐患：
// 第 1 页读完到第 2 页之间，已读行进回收站、另一行的排序字段（mtime/updated_timestamp）
// 发生变化。用 offset 游标会漏掉原第 201 条；按不可变 id 的游标必须仍完整且不重复地
// 遍历到所有仍存活的笔记。
func TestNoteRepository_ListLiveByIDBefore_SurvivesPageBetweenMutations(t *testing.T) {
	daoInst, cleanup := setupSyncWindowBatchEnv(t)
	defer cleanup()

	ctx := context.Background()
	const uid = int64(1)
	const total = 450
	const sameTs = int64(5000)

	userDB := daoInst.ResolveDB("user_" + fmt.Sprint(uid))
	require.NoError(t, userDB.AutoMigrate(&model.Note{}))
	rows := make([]model.Note, 0, total)
	for i := 0; i < total; i++ {
		path := fmt.Sprintf("notes/note-%04d.md", i)
		rows = append(rows, model.Note{
			VaultID:          batchVaultID,
			Action:           "create",
			Path:             path,
			PathHash:         util.EncodeHash32(path),
			ContentPurged:    1,
			Mtime:            sameTs,
			UpdatedTimestamp: sameTs,
		})
	}
	require.NoError(t, userDB.Create(&rows).Error)

	noteRepo := NewNoteRepository(daoInst)

	page1, err := noteRepo.ListLiveByIDBefore(ctx, batchVaultID, uid, 0, 200)
	require.NoError(t, err)
	require.Len(t, page1, 200)

	// Mutate between pages: delete two already-read rows (one is the page-1 tail),
	// and push another already-read row's mtime/updated_timestamp to the end so a
	// mtime-ordered OR updated_timestamp-ordered offset scan would shift.
	deletedIDs := []int64{page1[0].ID, page1[len(page1)-1].ID}
	require.NoError(t, userDB.Model(&model.Note{}).
		Where("id IN ?", deletedIDs).
		Updates(map[string]any{"action": "delete", "rename": 0, "content_purged": 0, "updated_timestamp": sameTs + 100}).Error)
	movedID := page1[10].ID
	require.NoError(t, userDB.Model(&model.Note{}).
		Where("id = ?", movedID).
		Update("mtime", int64(999999)).Error)

	seen := make(map[int64]int, total)
	visited := make([]int64, 0, total)
	appendPage := func(page []*domain.Note) {
		for _, n := range page {
			seen[n.ID]++
			visited = append(visited, n.ID)
		}
	}
	appendPage(page1)
	beforeID := page1[len(page1)-1].ID
	for {
		page, err := noteRepo.ListLiveByIDBefore(ctx, batchVaultID, uid, beforeID, 200)
		require.NoError(t, err)
		require.LessOrEqual(t, len(page), 200)
		if len(page) == 0 {
			break
		}
		for i := 1; i < len(page); i++ {
			require.Greater(t, page[i-1].ID, page[i].ID, "id desc cursor order")
		}
		require.Less(t, page[len(page)-1].ID, beforeID, "next page must be strictly below previous cursor")
		appendPage(page)
		if len(page) < 200 {
			break
		}
		beforeID = page[len(page)-1].ID
	}

	for id, count := range seen {
		require.Equal(t, 1, count, "note %d visited %d times", id, count)
	}
	// Every original row except the two soft-deleted ones must have been visited.
	for _, id := range deletedIDs {
		_, ok := seen[id]
		require.True(t, ok, "deleted row %d was already read on page 1 and must be kept", id)
	}
	require.Len(t, seen, total)
	require.Contains(t, seen, movedID)

	// The page-2 rows must start strictly below the page-1 tail: row at original
	// index 200 (the 201st line) is present even though two rows above it are gone.
	firstOfSecondPage := visited[200]
	require.Less(t, firstOfSecondPage, page1[len(page1)-1].ID)
}

// TestFileRepository_ListLiveByIDBefore_SurvivesPageBetweenMutations mirrors the note
// test for attachments.
// TestFileRepository_ListLiveByIDBefore_SurvivesPageBetweenMutations 对附件镜像验证
// 页间删除/改排序字段不影响按主键游标完整遍历。
func TestFileRepository_ListLiveByIDBefore_SurvivesPageBetweenMutations(t *testing.T) {
	daoInst, cleanup := setupSyncWindowBatchEnv(t)
	defer cleanup()

	ctx := context.Background()
	const uid = int64(1)
	const total = 450
	const sameTs = int64(5000)

	rows := make([]model.File, 0, total)
	for i := 0; i < total; i++ {
		path := fmt.Sprintf("assets/file-%04d.bin", i)
		rows = append(rows, model.File{
			VaultID:          batchVaultID,
			Action:           "create",
			Path:             path,
			PathHash:         util.EncodeHash32(path),
			ContentHash:      fmt.Sprintf("hash-%04d", i),
			Mtime:            sameTs,
			UpdatedTimestamp: sameTs,
		})
	}
	seedFileRows(t, daoInst, uid, rows)
	userDB := daoInst.ResolveDB("user_file_" + fmt.Sprint(uid))

	fileRepo := NewFileRepository(daoInst)
	page1, err := fileRepo.ListLiveByIDBefore(ctx, batchVaultID, uid, 0, 200)
	require.NoError(t, err)
	require.Len(t, page1, 200)

	deletedID := page1[0].ID
	require.NoError(t, userDB.Model(&model.File{}).
		Where("id = ?", deletedID).
		Updates(map[string]any{"action": "delete", "rename": 0, "content_purged": 0, "updated_timestamp": sameTs + 100}).Error)
	require.NoError(t, userDB.Model(&model.File{}).
		Where("id = ?", page1[10].ID).
		Update("mtime", int64(999999)).Error)

	seen := make(map[int64]int, total)
	for _, f := range page1 {
		seen[f.ID]++
	}
	beforeID := page1[len(page1)-1].ID
	for {
		page, err := fileRepo.ListLiveByIDBefore(ctx, batchVaultID, uid, beforeID, 200)
		require.NoError(t, err)
		require.LessOrEqual(t, len(page), 200)
		if len(page) == 0 {
			break
		}
		for i := 1; i < len(page); i++ {
			require.Greater(t, page[i-1].ID, page[i].ID, "id desc cursor order")
		}
		for _, f := range page {
			seen[f.ID]++
		}
		if len(page) < 200 {
			break
		}
		beforeID = page[len(page)-1].ID
	}
	require.Len(t, seen, total)
	for id, count := range seen {
		require.Equal(t, 1, count, "file %d visited %d times", id, count)
	}
	require.Contains(t, seen, deletedID)
}

// TestNoteRepository_ListUpdatedByIDBefore_IncludesTombstonesAndSurvivesChanges
// verifies the incremental walk keeps updated_timestamp > timestamp filtering,
// forwards delete tombstones, and tolerates between-page deletions and timestamp
// changes without skipping unmodified rows.
// TestNoteRepository_ListUpdatedByIDBefore_IncludesTombstonesAndSurvivesChanges 验证
// 增量遍历保持 updated_timestamp > timestamp 过滤、转发删除墓碑，并容忍页间删除与
// 时间戳变化而不漏掉未变行。
func TestNoteRepository_ListUpdatedByIDBefore_IncludesTombstonesAndSurvivesChanges(t *testing.T) {
	daoInst, cleanup := setupSyncWindowBatchEnv(t)
	defer cleanup()

	ctx := context.Background()
	const uid = int64(1)
	const since = int64(1000)
	const total = 450

	userDB := daoInst.ResolveDB("user_" + fmt.Sprint(uid))
	require.NoError(t, userDB.AutoMigrate(&model.Note{}))
	rows := make([]model.Note, 0, total)
	for i := 0; i < total; i++ {
		path := fmt.Sprintf("notes/inc-%04d.md", i)
		action := "create"
		if i%50 == 0 {
			action = "delete"
		}
		rows = append(rows, model.Note{
			VaultID:          batchVaultID,
			Action:           action,
			Path:             path,
			PathHash:         util.EncodeHash32(path),
			ContentPurged:    1,
			Mtime:            since + 500,
			UpdatedTimestamp: since + 500,
		})
	}
	// Rows older than or equal to the cutoff must not appear.
	for i := 0; i < 5; i++ {
		path := fmt.Sprintf("notes/old-%04d.md", i)
		rows = append(rows, model.Note{
			VaultID:          batchVaultID,
			Action:           "create",
			Path:             path,
			PathHash:         util.EncodeHash32(path),
			ContentPurged:    1,
			Mtime:            since,
			UpdatedTimestamp: since,
		})
	}
	require.NoError(t, userDB.Create(&rows).Error)

	noteRepo := NewNoteRepository(daoInst)
	page1, err := noteRepo.ListUpdatedByIDBefore(ctx, since, batchVaultID, uid, 0, 200)
	require.NoError(t, err)
	require.Len(t, page1, 200)

	// Between pages: an already-read live row is deleted and its updated_timestamp
	// bumped, and another already-read row gets its timestamp bumped as well.
	require.NoError(t, userDB.Model(&model.Note{}).
		Where("id = ?", page1[5].ID).
		Updates(map[string]any{"action": "delete", "updated_timestamp": since + 10000}).Error)
	require.NoError(t, userDB.Model(&model.Note{}).
		Where("id = ?", page1[7].ID).
		Update("updated_timestamp", since+20000).Error)

	seen := make(map[int64]int, total)
	for _, n := range page1 {
		seen[n.ID]++
	}
	beforeID := page1[len(page1)-1].ID
	for {
		page, err := noteRepo.ListUpdatedByIDBefore(ctx, since, batchVaultID, uid, beforeID, 200)
		require.NoError(t, err)
		require.LessOrEqual(t, len(page), 200)
		if len(page) == 0 {
			break
		}
		for _, n := range page {
			require.Greater(t, n.UpdatedTimestamp, since)
			seen[n.ID]++
		}
		if len(page) < 200 {
			break
		}
		beforeID = page[len(page)-1].ID
	}
	require.Len(t, seen, total)
	for id, count := range seen {
		require.Equal(t, 1, count, "note %d visited %d times", id, count)
	}
	for i := 0; i < total; i += 50 {
		require.Contains(t, seen, int64(i+1), "tombstone %d must be included", i)
	}
	for i := total; i < total+5; i++ {
		require.NotContains(t, seen, int64(i+1), "row at/before cutoff must be excluded")
	}
}

// TestFileRepository_ListUpdatedByIDBefore_IncludesTombstones verifies the incremental
// attachment walk filters by updated_timestamp, includes tombstones and follows the id
// cursor strictly downward across pages.
// TestFileRepository_ListUpdatedByIDBefore_IncludesTombstones 验证附件增量遍历按
// updated_timestamp 过滤、包含墓碑并严格按 id 游标向下翻页。
func TestFileRepository_ListUpdatedByIDBefore_IncludesTombstones(t *testing.T) {
	daoInst, cleanup := setupSyncWindowBatchEnv(t)
	defer cleanup()

	ctx := context.Background()
	const uid = int64(1)
	const since = int64(1000)
	const total = 410

	rows := make([]model.File, 0, total)
	for i := 0; i < total; i++ {
		path := fmt.Sprintf("assets/inc-%04d.bin", i)
		action := "create"
		if i%40 == 0 {
			action = "delete"
		}
		rows = append(rows, model.File{
			VaultID:          batchVaultID,
			Action:           action,
			Path:             path,
			PathHash:         util.EncodeHash32(path),
			ContentHash:      fmt.Sprintf("hash-%04d", i),
			Mtime:            since + 500,
			UpdatedTimestamp: since + 500,
		})
	}
	seedFileRows(t, daoInst, uid, rows)

	fileRepo := NewFileRepository(daoInst)
	seen := make(map[int64]int, total)
	beforeID := int64(0)
	var prevCursor int64
	for {
		page, err := fileRepo.ListUpdatedByIDBefore(ctx, since, batchVaultID, uid, beforeID, 200)
		require.NoError(t, err)
		require.LessOrEqual(t, len(page), 200)
		if len(page) == 0 {
			break
		}
		for i := 1; i < len(page); i++ {
			require.Greater(t, page[i-1].ID, page[i].ID)
		}
		if beforeID > 0 {
			require.Less(t, page[0].ID, prevCursor)
		}
		for _, f := range page {
			require.Greater(t, f.UpdatedTimestamp, since)
			seen[f.ID]++
		}
		if len(page) < 200 {
			break
		}
		prevCursor = page[len(page)-1].ID
		beforeID = prevCursor
	}
	require.Len(t, seen, total)
	for id, count := range seen {
		require.Equal(t, 1, count, "file %d visited %d times", id, count)
	}
	for i := 0; i < total; i += 40 {
		require.Contains(t, seen, int64(i+1), "tombstone %d must be included", i)
	}
}
