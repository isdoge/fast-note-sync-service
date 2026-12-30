package dao

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/haierkeys/fast-note-sync-service/internal/domain"
	"github.com/haierkeys/fast-note-sync-service/internal/model"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func createHistoryFixtures(t *testing.T, repo domain.NoteHistoryRepository, uid, noteID int64, versions []int64) []int64 {
	t.Helper()
	ids := make([]int64, 0, len(versions))
	for _, v := range versions {
		h, err := repo.Create(context.Background(), &domain.NoteHistory{
			NoteID:      noteID,
			VaultID:     1,
			Path:        fmt.Sprintf("note-%d.md", noteID),
			DiffPatch:   fmt.Sprintf("patch-v%d", v),
			Content:     fmt.Sprintf("content-v%d", v),
			ContentHash: fmt.Sprintf("hash-v%d", v),
			Version:     v,
			CreatedAt:   time.Now(),
			UpdatedAt:   time.Now(),
		}, uid)
		require.NoError(t, err)
		ids = append(ids, h.ID)
	}
	return ids
}

func remainingVersions(t *testing.T, repo domain.NoteHistoryRepository, uid, noteID int64) []int64 {
	t.Helper()
	list, total, err := repo.ListByNoteID(context.Background(), noteID, 1, 10000, uid)
	require.NoError(t, err)
	require.Equal(t, int64(len(list)), total)
	out := make([]int64, 0, len(list))
	for _, h := range list {
		out = append(out, h.Version)
	}
	return out
}

// TestNoteHistoryRepository_DeleteExcessByNoteID_KeepsNewestAndIsolates 验证只保留
// 最新 keepVersions 个版本、一次清掉全部超量记录与目录，并且不波及其它笔记与其它用户。
func TestNoteHistoryRepository_DeleteExcessByNoteID_KeepsNewestAndIsolates(t *testing.T) {
	daoInst, cleanup := setupSyncWindowBatchEnv(t)
	defer cleanup()
	repo := NewNoteHistoryRepository(daoInst)
	ctx := context.Background()

	const uid1, uid2 = int64(1), int64(2)
	const noteID, otherNoteID = int64(100), int64(200)

	ids := createHistoryFixtures(t, repo, uid1, noteID, []int64{1, 2, 3, 4, 5})
	otherIDs := createHistoryFixtures(t, repo, uid1, otherNoteID, []int64{1, 2})
	uid2IDs := createHistoryFixtures(t, repo, uid2, noteID, []int64{1, 2, 3})

	require.NoError(t, repo.DeleteExcessByNoteID(ctx, noteID, 3, uid1))

	require.Equal(t, []int64{5, 4, 3}, remainingVersions(t, repo, uid1, noteID))
	for i := 0; i < 2; i++ {
		_, err := os.Stat(daoInst.GetNoteHistoryFolderPath(uid1, ids[i]))
		require.True(t, os.IsNotExist(err), "excess history folder %d should be removed", ids[i])
	}
	for i := 2; i < len(ids); i++ {
		_, err := os.Stat(daoInst.GetNoteHistoryFolderPath(uid1, ids[i]))
		require.NoError(t, err, "kept history folder %d should remain", ids[i])
	}

	require.Equal(t, []int64{2, 1}, remainingVersions(t, repo, uid1, otherNoteID))
	for _, id := range otherIDs {
		_, err := os.Stat(daoInst.GetNoteHistoryFolderPath(uid1, id))
		require.NoError(t, err)
	}

	require.Equal(t, []int64{3, 2, 1}, remainingVersions(t, repo, uid2, noteID))
	for _, id := range uid2IDs {
		_, err := os.Stat(daoInst.GetNoteHistoryFolderPath(uid2, id))
		require.NoError(t, err)
	}
}

// TestNoteHistoryRepository_DeleteExcessByNoteID_NonPositiveKeepsUnlimited 验证
// keepVersions 为 0 或负数表示无限保留，不删除任何记录与目录。
func TestNoteHistoryRepository_DeleteExcessByNoteID_NonPositiveKeepsUnlimited(t *testing.T) {
	daoInst, cleanup := setupSyncWindowBatchEnv(t)
	defer cleanup()
	repo := NewNoteHistoryRepository(daoInst)
	ctx := context.Background()

	ids := createHistoryFixtures(t, repo, 1, 100, []int64{1, 2, 3})

	require.NoError(t, repo.DeleteExcessByNoteID(ctx, 100, 0, 1))
	require.NoError(t, repo.DeleteExcessByNoteID(ctx, 100, -5, 1))

	require.Equal(t, []int64{3, 2, 1}, remainingVersions(t, repo, 1, 100))
	for _, id := range ids {
		_, err := os.Stat(daoInst.GetNoteHistoryFolderPath(1, id))
		require.NoError(t, err)
	}
}

// TestNoteHistoryRepository_DeleteExcessByNoteID_BatchesOver500 验证超量记录超过
// 500 条时分批删除，1205 条保留 5 条后剩余 1200 条全部删除且无遗漏。
func TestNoteHistoryRepository_DeleteExcessByNoteID_BatchesOver500(t *testing.T) {
	daoInst, cleanup := setupSyncWindowBatchEnv(t)
	defer cleanup()
	repo := NewNoteHistoryRepository(daoInst).(*noteHistoryRepository)
	ctx := context.Background()

	const uid, noteID = int64(1), int64(300)
	_ = repo.noteHistory(uid)
	db := daoInst.ResolveDB(repo.GetKey(uid))

	const total = 1205 // 超量 1200 条 = 500 + 500 + 200
	rows := make([]model.NoteHistory, 0, total)
	for v := 1; v <= total; v++ {
		rows = append(rows, model.NoteHistory{
			NoteID: noteID, VaultID: 1, Path: "big.md",
			Version: int64(v), ContentHash: fmt.Sprintf("h-%d", v),
		})
	}
	require.NoError(t, db.CreateInBatches(&rows, 200).Error)

	deletedSample := []int64{rows[0].ID, rows[total-6].ID}
	keepIDs := make([]int64, 0, 5)
	for _, r := range rows[total-5:] {
		keepIDs = append(keepIDs, r.ID)
	}
	for _, id := range append(append([]int64{}, deletedSample...), keepIDs...) {
		folder := daoInst.GetNoteHistoryFolderPath(uid, id)
		require.NoError(t, os.MkdirAll(folder, 0755))
		require.NoError(t, os.WriteFile(folder+"/content.txt", []byte("x"), 0644))
	}

	require.NoError(t, repo.DeleteExcessByNoteID(ctx, noteID, 5, uid))

	var count int64
	require.NoError(t, db.Model(&model.NoteHistory{}).Where("note_id = ?", noteID).Count(&count).Error)
	require.Equal(t, int64(5), count)

	var kept []int64
	require.NoError(t, db.Model(&model.NoteHistory{}).Where("note_id = ?", noteID).Order("version DESC").Pluck("version", &kept).Error)
	require.Equal(t, []int64{1205, 1204, 1203, 1202, 1201}, kept)

	for _, id := range deletedSample {
		_, err := os.Stat(daoInst.GetNoteHistoryFolderPath(uid, id))
		require.True(t, os.IsNotExist(err))
	}
	for _, id := range keepIDs {
		_, err := os.Stat(daoInst.GetNoteHistoryFolderPath(uid, id))
		require.NoError(t, err)
	}
}

// TestNoteHistoryRepository_DeleteExcessByNoteID_MissingFilesDoNotBlockCleanup 验证
// 历史文件缺失时仍能完成清理：旧实现逐行加载正文会因缺文件报错而静默跳过。
func TestNoteHistoryRepository_DeleteExcessByNoteID_MissingFilesDoNotBlockCleanup(t *testing.T) {
	daoInst, cleanup := setupSyncWindowBatchEnv(t)
	defer cleanup()
	repo := NewNoteHistoryRepository(daoInst)
	ctx := context.Background()

	ids := createHistoryFixtures(t, repo, 1, 100, []int64{1, 2, 3, 4})
	folder := daoInst.GetNoteHistoryFolderPath(1, ids[0])
	require.NoError(t, os.Remove(folder+"/content.txt"))
	require.NoError(t, os.Remove(folder+"/diff.patch"))

	require.NoError(t, repo.DeleteExcessByNoteID(ctx, 100, 2, 1))
	require.Equal(t, []int64{4, 3}, remainingVersions(t, repo, 1, 100))
	for i := 0; i < 2; i++ {
		_, err := os.Stat(daoInst.GetNoteHistoryFolderPath(1, ids[i]))
		require.True(t, os.IsNotExist(err))
	}
}

// TestNoteHistoryRepository_DeleteExcessByNoteID_DBDeleteFailureKeepsFolders 验证
// 数据库删除失败时返回错误、行保留，且不会先删掉历史目录。
func TestNoteHistoryRepository_DeleteExcessByNoteID_DBDeleteFailureKeepsFolders(t *testing.T) {
	daoInst, cleanup := setupSyncWindowBatchEnv(t)
	defer cleanup()
	repo := NewNoteHistoryRepository(daoInst)
	ctx := context.Background()

	ids := createHistoryFixtures(t, repo, 1, 100, []int64{1, 2, 3, 4})

	db := daoInst.ResolveDB(repo.(*noteHistoryRepository).GetKey(1))
	require.NoError(t, db.Callback().Delete().Before("gorm:delete").Register("test:fail_note_history_delete", func(tx *gorm.DB) {
		tx.AddError(errors.New("injected delete failure"))
	}))

	err := repo.DeleteExcessByNoteID(ctx, 100, 2, 1)
	require.Error(t, err)

	require.Equal(t, []int64{4, 3, 2, 1}, remainingVersions(t, repo, 1, 100))
	for _, id := range ids {
		_, statErr := os.Stat(daoInst.GetNoteHistoryFolderPath(1, id))
		require.NoError(t, statErr, "folder %d must remain when DB delete fails", id)
	}
}

// TestNoteHistoryRepository_DeleteExcessByNoteID_OrdersByVersionThenIDDesc 验证
// 稳定排序：按 Version DESC、ID DESC 保留最新版本，同版本时保留 ID 更大者。
func TestNoteHistoryRepository_DeleteExcessByNoteID_OrdersByVersionThenIDDesc(t *testing.T) {
	daoInst, cleanup := setupSyncWindowBatchEnv(t)
	defer cleanup()
	repo := NewNoteHistoryRepository(daoInst).(*noteHistoryRepository)
	ctx := context.Background()

	const uid, noteID = int64(1), int64(400)
	_ = repo.noteHistory(uid)
	db := daoInst.ResolveDB(repo.GetKey(uid))

	rows := []model.NoteHistory{
		{NoteID: noteID, VaultID: 1, Path: "a.md", Version: 3},
		{NoteID: noteID, VaultID: 1, Path: "a.md", Version: 2},
		{NoteID: noteID, VaultID: 1, Path: "a.md", Version: 2},
		{NoteID: noteID, VaultID: 1, Path: "a.md", Version: 1},
	}
	require.NoError(t, db.Create(&rows).Error)

	require.NoError(t, repo.DeleteExcessByNoteID(ctx, noteID, 2, uid))

	var remaining []int64
	require.NoError(t, db.Model(&model.NoteHistory{}).Where("note_id = ?", noteID).Order("version DESC, id DESC").Pluck("id", &remaining).Error)
	require.Equal(t, []int64{rows[0].ID, rows[2].ID}, remaining)
}
