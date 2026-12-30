package dao

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/haierkeys/fast-note-sync-service/internal/domain"
	"github.com/haierkeys/fast-note-sync-service/internal/model"
	"github.com/haierkeys/fast-note-sync-service/pkg/util"
	"github.com/stretchr/testify/require"
)

// seedMetaRows 直接向用户库插入笔记元数据行（不经过 Create，因而磁盘上没有 content.txt）。
// 这些行就是「幽灵笔记」：任何走 toDomain/fillNoteContent 的读取都会因缺正文文件报错。
func seedMetaRows(t *testing.T, daoInst *Dao, uid int64, rows []model.Note) {
	t.Helper()
	userDB := daoInst.ResolveDB("user_" + fmt.Sprint(uid))
	require.NoError(t, userDB.AutoMigrate(&model.Note{}))
	require.NoError(t, userDB.Create(&rows).Error)
}

func ghostRows(vaultID int64) []model.Note {
	h := func(p string) string { return util.EncodeHash32(p) }
	return []model.Note{
		{VaultID: vaultID, Action: "create", Path: "notes/live.md", PathHash: h("notes/live.md"), ContentHash: "c-live", Size: 11, Version: 1},
		{VaultID: vaultID, Action: "modify", Path: "notes/other.md", PathHash: h("notes/other.md"), ContentHash: "c-other", Size: 22, Version: 2},
		{VaultID: vaultID, Action: "delete", Path: "notes/gone.md", PathHash: h("notes/gone.md"), ContentHash: "c-gone", Size: 33, Version: 3},
		// 回收站里被清空过的墓碑（rename=2 / contentPurged=1）：回收站列表必须排除。
		{VaultID: vaultID, Action: "delete", Rename: 2, ContentPurged: 1, Path: "notes/purged.md", PathHash: h("notes/purged.md"), ContentHash: "c-purged", Size: 44, Version: 4},
		// 另一库同路径行：不得串库。
		{VaultID: vaultID + 1, Action: "create", Path: "notes/live.md", PathHash: h("notes/live.md"), ContentHash: "c-other-vault", Size: 99, Version: 9},
	}
}

// TestNoteRepository_ListMeta_FiltersAndPaths 验证 ListMeta 与 List 走同一套过滤、排序、
// paths 精确筛选与分页语义，且不读正文（幽灵行不会导致报错）。
func TestNoteRepository_ListMeta_FiltersAndPaths(t *testing.T) {
	daoInst, cleanup := setupSyncWindowBatchEnv(t)
	defer cleanup()

	ctx := context.Background()
	const uid = int64(1)
	seedMetaRows(t, daoInst, uid, ghostRows(batchVaultID))
	repo := NewNoteRepository(daoInst)

	t.Run("live excludes recycle and purged tombstones", func(t *testing.T) {
		got, err := repo.ListMeta(ctx, batchVaultID, 1, 100, uid, "", false, "", false, "", "", nil)
		require.NoError(t, err)
		paths := make([]string, 0, len(got))
		for _, n := range got {
			paths = append(paths, n.Path)
			require.Empty(t, n.Content, "ListMeta 不得加载正文")
			require.Empty(t, n.ContentLastSnapshot, "ListMeta 不得加载快照")
			require.Equal(t, batchVaultID, n.VaultID)
		}
		require.ElementsMatch(t, []string{"notes/live.md", "notes/other.md"}, paths)
	})

	t.Run("recycle keeps only clearable tombstones", func(t *testing.T) {
		got, err := repo.ListMeta(ctx, batchVaultID, 1, 100, uid, "", true, "", false, "", "", nil)
		require.NoError(t, err)
		require.Len(t, got, 1)
		require.Equal(t, "notes/gone.md", got[0].Path)
		require.Equal(t, domain.NoteActionDelete, got[0].Action)
	})

	t.Run("paths filters exactly and ignores other vaults", func(t *testing.T) {
		// paths 模式忽略 keyword，但仍沿用 isRecycle 的状态过滤：存活列表里只命中存活行。
		got, err := repo.ListMeta(ctx, batchVaultID, 1, 100, uid, "", false, "", false, "", "",
			[]string{"notes/live.md", "notes/gone.md", "notes/missing.md"})
		require.NoError(t, err)
		require.Len(t, got, 1)
		require.Equal(t, "notes/live.md", got[0].Path)
		require.Equal(t, "c-live", got[0].ContentHash)

		// 回收站列表里同一组 paths 只命中回收站行；另一库同路径行不串入。
		got, err = repo.ListMeta(ctx, batchVaultID, 1, 100, uid, "", true, "", false, "", "",
			[]string{"notes/live.md", "notes/gone.md", "notes/purged.md"})
		require.NoError(t, err)
		require.Len(t, got, 1)
		require.Equal(t, "notes/gone.md", got[0].Path)
		require.Equal(t, "c-gone", got[0].ContentHash)
	})

	t.Run("keyword filters path via LIKE", func(t *testing.T) {
		got, err := repo.ListMeta(ctx, batchVaultID, 1, 100, uid, "other", false, "", false, "", "", nil)
		require.NoError(t, err)
		require.Len(t, got, 1)
		require.Equal(t, "notes/other.md", got[0].Path)
	})

	t.Run("pagination matches ListCount", func(t *testing.T) {
		total, err := repo.ListCount(ctx, batchVaultID, uid, "", false, "", false, nil)
		require.NoError(t, err)
		require.Equal(t, int64(2), total)
		page1, err := repo.ListMeta(ctx, batchVaultID, 1, 1, uid, "", false, "", false, "path", "asc", nil)
		require.NoError(t, err)
		page2, err := repo.ListMeta(ctx, batchVaultID, 2, 1, uid, "", false, "", false, "path", "asc", nil)
		require.NoError(t, err)
		require.Len(t, page1, 1)
		require.Len(t, page2, 1)
		require.Equal(t, "notes/live.md", page1[0].Path)
		require.Equal(t, "notes/other.md", page2[0].Path)
	})

	t.Run("List still reports missing content file", func(t *testing.T) {
		// 原读正文的 List 对幽灵行仍报错：这是未迁移到元数据的读取路径的既有行为，不应退化。
		_, err := repo.List(ctx, batchVaultID, 1, 100, uid, "", false, "", false, "", "", nil)
		require.Error(t, err)
		require.ErrorIs(t, err, os.ErrNotExist)
	})
}

// TestNoteRepository_MetaLookups_SkipContentFiles 验证 GetMetaByID / ListByIDsMeta /
// GetMetaByPathHash 在磁盘缺正文时仍返回完整元数据，而原读正文方法仍报 ErrNotExist。
func TestNoteRepository_MetaLookups_SkipContentFiles(t *testing.T) {
	daoInst, cleanup := setupSyncWindowBatchEnv(t)
	defer cleanup()

	ctx := context.Background()
	const uid = int64(1)
	rows := ghostRows(batchVaultID)
	seedMetaRows(t, daoInst, uid, rows)
	repo := NewNoteRepository(daoInst)

	// 对照：磁盘上确实没有正文文件。
	_, _, err := daoInst.LoadContentFromFile(daoInst.GetNoteFolderPath(uid, rows[0].ID), "content.txt")
	require.NoError(t, err)

	t.Run("GetMetaByID", func(t *testing.T) {
		got, err := repo.GetMetaByID(ctx, rows[1].ID, uid)
		require.NoError(t, err)
		require.Equal(t, "notes/other.md", got.Path)
		require.Equal(t, "c-other", got.ContentHash)
		require.Equal(t, int64(22), got.Size)
		require.Equal(t, int64(2), got.Version)
		require.Equal(t, domain.NoteActionModify, got.Action)
		require.Empty(t, got.Content)

		_, err = repo.GetByID(ctx, rows[1].ID, uid)
		require.ErrorIs(t, err, os.ErrNotExist)

		_, err = repo.GetMetaByID(ctx, rows[4].ID, uid) // 另一库行通过 ID 仍可查到：ID 查询本就不按 vault 过滤
		require.NoError(t, err)
	})

	t.Run("ListByIDsMeta", func(t *testing.T) {
		ids := []int64{rows[0].ID, rows[2].ID, rows[4].ID}
		got, err := repo.ListByIDsMeta(ctx, ids, uid)
		require.NoError(t, err)
		require.Len(t, got, 3)
		byID := map[int64]*domain.Note{}
		for _, n := range got {
			byID[n.ID] = n
			require.Empty(t, n.Content)
		}
		require.Equal(t, "c-live", byID[rows[0].ID].ContentHash)
		require.Equal(t, domain.NoteActionDelete, byID[rows[2].ID].Action)
		require.Equal(t, batchVaultID+1, byID[rows[4].ID].VaultID)

		empty, err := repo.ListByIDsMeta(ctx, nil, uid)
		require.NoError(t, err)
		require.Empty(t, empty)

		_, err = repo.ListByIDs(ctx, ids, uid)
		require.ErrorIs(t, err, os.ErrNotExist)
	})

	t.Run("GetMetaByPathHash", func(t *testing.T) {
		got, err := repo.GetMetaByPathHash(ctx, util.EncodeHash32("notes/live.md"), batchVaultID, uid, false)
		require.NoError(t, err)
		require.Equal(t, "notes/live.md", got.Path)
		require.Equal(t, "c-live", got.ContentHash)
		require.Empty(t, got.Content)

		// includeDeleted=false 时墓碑不参与；includeDeleted=true 时可取到回收站行。
		_, err = repo.GetMetaByPathHash(ctx, util.EncodeHash32("notes/gone.md"), batchVaultID, uid, false)
		require.Error(t, err)
		gone, err := repo.GetMetaByPathHash(ctx, util.EncodeHash32("notes/gone.md"), batchVaultID, uid, true)
		require.NoError(t, err)
		require.Equal(t, domain.NoteActionDelete, gone.Action)

		// 同哈希多路径仍返回歧义错误，不因改为元数据查询而放过。
		a, b := "Aa.md", "BB.md"
		require.Equal(t, util.EncodeHash32(a), util.EncodeHash32(b))
		seedMetaRows(t, daoInst, uid, []model.Note{
			{VaultID: batchVaultID, Action: "create", Path: a, PathHash: util.EncodeHash32(a), ContentHash: "A"},
			{VaultID: batchVaultID, Action: "create", Path: b, PathHash: util.EncodeHash32(b), ContentHash: "B"},
		})
		_, err = repo.GetMetaByPathHash(ctx, util.EncodeHash32(a), batchVaultID, uid, false)
		require.ErrorIs(t, err, domain.ErrAmbiguousPathHash)

		_, err = repo.GetByPathHash(ctx, util.EncodeHash32("notes/live.md"), batchVaultID, uid)
		require.ErrorIs(t, err, os.ErrNotExist)
	})
}

// TestNoteRepository_GetMetaByPathHashAndPathIncludeRecycle_GhostRow 验证回收站清空
// 单条时使用的精确路径元数据查询：同哈希碰撞路径下只命中请求路径，缺正文文件不报错，
// 并保持回收站过滤（delete、rename=0、contentPurged=0）；原读正文方法对同一行仍报错。
func TestNoteRepository_GetMetaByPathHashAndPathIncludeRecycle_GhostRow(t *testing.T) {
	daoInst, cleanup := setupSyncWindowBatchEnv(t)
	defer cleanup()

	ctx := context.Background()
	const uid = int64(1)
	a, b := "Aa.md", "BB.md"
	h := util.EncodeHash32(a)
	rows := []model.Note{
		{VaultID: batchVaultID, Action: "delete", Path: a, PathHash: h, ContentHash: "A", Size: 1},
		{VaultID: batchVaultID, Action: "delete", Path: b, PathHash: h, ContentHash: "B", Size: 2},
		{VaultID: batchVaultID, Action: "delete", Rename: 2, ContentPurged: 1, Path: "Cc.md", PathHash: util.EncodeHash32("Cc.md"), ContentHash: "C"},
		{VaultID: batchVaultID, Action: "create", Path: "Dd.md", PathHash: util.EncodeHash32("Dd.md"), ContentHash: "D"},
	}
	seedMetaRows(t, daoInst, uid, rows)
	repo := NewNoteRepository(daoInst)

	got, err := repo.GetMetaByPathHashAndPathIncludeRecycle(ctx, h, b, batchVaultID, uid, true)
	require.NoError(t, err)
	require.Equal(t, b, got.Path)
	require.Equal(t, "B", got.ContentHash)
	require.Equal(t, int64(2), got.Size)
	require.Empty(t, got.Content)

	// 不带路径时同哈希多路径必须报歧义，而不是随便取一行。
	_, err = repo.GetMetaByPathHashAndPathIncludeRecycle(ctx, h, "", batchVaultID, uid, true)
	require.ErrorIs(t, err, domain.ErrAmbiguousPathHash)

	// 已清空过的墓碑与存活行都不在回收站查询结果里。
	_, err = repo.GetMetaByPathHashAndPathIncludeRecycle(ctx, util.EncodeHash32("Cc.md"), "Cc.md", batchVaultID, uid, true)
	require.Error(t, err)
	_, err = repo.GetMetaByPathHashAndPathIncludeRecycle(ctx, util.EncodeHash32("Dd.md"), "Dd.md", batchVaultID, uid, true)
	require.Error(t, err)

	// isRecycle=false 时只取存活行。
	live, err := repo.GetMetaByPathHashAndPathIncludeRecycle(ctx, util.EncodeHash32("Dd.md"), "Dd.md", batchVaultID, uid, false)
	require.NoError(t, err)
	require.Equal(t, "D", live.ContentHash)

	// 原读正文方法对同一行仍报缺文件：证明元数据方法确实绕过了磁盘读取。
	_, err = repo.GetByPathHashAndPathIncludeRecycle(ctx, h, b, batchVaultID, uid, true)
	require.ErrorIs(t, err, os.ErrNotExist)

	// 落盘正文后，原方法恢复可用，且与元数据方法字段一致。
	folder := daoInst.GetNoteFolderPath(uid, rows[1].ID)
	require.NoError(t, os.MkdirAll(folder, 0755))
	require.NoError(t, os.WriteFile(filepath.Join(folder, "content.txt"), []byte("body-B"), 0644))
	withBody, err := repo.GetByPathHashAndPathIncludeRecycle(ctx, h, b, batchVaultID, uid, true)
	require.NoError(t, err)
	require.Equal(t, "body-B", withBody.Content)
	require.Equal(t, got.ContentHash, withBody.ContentHash)
	require.Equal(t, got.Size, withBody.Size)
	require.Equal(t, got.Revision, withBody.Revision)
}
