package dao

import (
	"context"
	"fmt"
	"testing"

	"github.com/haierkeys/fast-note-sync-service/internal/model"
	"github.com/haierkeys/fast-note-sync-service/pkg/util"
	"github.com/stretchr/testify/require"
)

func requireUniquePaginationIDs(t *testing.T, ids []int64) {
	t.Helper()
	seen := make(map[int64]struct{}, len(ids))
	for _, id := range ids {
		_, dup := seen[id]
		require.False(t, dup, "duplicate id %d across pages", id)
		seen[id] = struct{}{}
	}
}

// TestNoteRepository_ListPaginationStableWithSameTimestamp verifies that both the
// full List path (page-based) and the incremental timestamp path (offset-based)
// return every row exactly once when all rows share the same mtime/updated_timestamp.
// TestNoteRepository_ListPaginationStableWithSameTimestamp 验证所有行 mtime 与
// updated_timestamp 相同时，全量 List 分页与增量时间戳分页都无重复无遗漏，且顺序稳定。
func TestNoteRepository_ListPaginationStableWithSameTimestamp(t *testing.T) {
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

	// Full list: page 1..N with page size 200.
	var listIDs []int64
	for page := 1; ; page++ {
		pageRows, err := noteRepo.List(ctx, batchVaultID, page, 200, uid, "", false, "", false, "", "", nil)
		require.NoError(t, err)
		require.LessOrEqual(t, len(pageRows), 200)
		if len(pageRows) == 0 {
			break
		}
		for _, n := range pageRows {
			listIDs = append(listIDs, n.ID)
		}
		if len(pageRows) < 200 {
			break
		}
	}
	require.Len(t, listIDs, total)
	requireUniquePaginationIDs(t, listIDs)
	for i := 1; i < len(listIDs); i++ {
		require.Greater(t, listIDs[i-1], listIDs[i], "equal mtime rows must tie-break by id desc")
	}

	// Incremental: offset 0, 200, 400 ...
	var incIDs []int64
	for offset := 0; ; offset += 200 {
		pageRows, err := noteRepo.ListByUpdatedTimestampPage(ctx, sameTs-1, batchVaultID, uid, offset, 200)
		require.NoError(t, err)
		require.LessOrEqual(t, len(pageRows), 200)
		if len(pageRows) == 0 {
			break
		}
		for _, n := range pageRows {
			incIDs = append(incIDs, n.ID)
		}
		if len(pageRows) < 200 {
			break
		}
	}
	require.Len(t, incIDs, total)
	requireUniquePaginationIDs(t, incIDs)
	for i := 1; i < len(incIDs); i++ {
		require.Greater(t, incIDs[i-1], incIDs[i], "equal updated_timestamp rows must tie-break by id desc")
	}

	all, err := noteRepo.ListByUpdatedTimestamp(ctx, sameTs-1, batchVaultID, uid)
	require.NoError(t, err)
	require.Len(t, all, total)
	allIDs := make([]int64, 0, len(all))
	for _, n := range all {
		allIDs = append(allIDs, n.ID)
	}
	require.Equal(t, incIDs, allIDs)
}

// TestFileRepository_ListPaginationStableWithSameTimestamp verifies attachment
// pagination stability for full List and incremental timestamp paging.
// TestFileRepository_ListPaginationStableWithSameTimestamp 验证附件全量 List 与增量
// 时间戳分页在相同时间戳下稳定、无重复无遗漏。
func TestFileRepository_ListPaginationStableWithSameTimestamp(t *testing.T) {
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

	fileRepo := NewFileRepository(daoInst)

	var listPaths []string
	for page := 1; ; page++ {
		pageRows, err := fileRepo.List(ctx, batchVaultID, page, 200, uid, "", false, "", "")
		require.NoError(t, err)
		require.LessOrEqual(t, len(pageRows), 200)
		if len(pageRows) == 0 {
			break
		}
		for _, f := range pageRows {
			listPaths = append(listPaths, f.Path)
		}
		if len(pageRows) < 200 {
			break
		}
	}
	require.Len(t, listPaths, total)
	seenPaths := make(map[string]struct{}, len(listPaths))
	for _, p := range listPaths {
		_, dup := seenPaths[p]
		require.False(t, dup, "duplicate path %s across pages", p)
		seenPaths[p] = struct{}{}
	}

	var incIDs []int64
	for offset := 0; ; offset += 200 {
		pageRows, err := fileRepo.ListByUpdatedTimestampPage(ctx, sameTs-1, batchVaultID, uid, offset, 200)
		require.NoError(t, err)
		require.LessOrEqual(t, len(pageRows), 200)
		if len(pageRows) == 0 {
			break
		}
		for _, f := range pageRows {
			incIDs = append(incIDs, f.ID)
		}
		if len(pageRows) < 200 {
			break
		}
	}
	require.Len(t, incIDs, total)
	requireUniquePaginationIDs(t, incIDs)
	for i := 1; i < len(incIDs); i++ {
		require.Greater(t, incIDs[i-1], incIDs[i], "equal updated_timestamp rows must tie-break by id desc")
	}
}
