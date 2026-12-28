package service_test

// 旧 CLI 非 BMP 正文码点哈希在镜像清单与条件写删中的一致性定向测试。
// Targeted tests for legacy codepoint hashes on non-BMP bodies across mirror manifest and conditional writes/deletes.

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/haierkeys/fast-note-sync-service/internal/config"
	"github.com/haierkeys/fast-note-sync-service/internal/dao"
	"github.com/haierkeys/fast-note-sync-service/internal/domain"
	domainmocks "github.com/haierkeys/fast-note-sync-service/internal/domain/mocks"
	"github.com/haierkeys/fast-note-sync-service/internal/dto"
	"github.com/haierkeys/fast-note-sync-service/internal/model"
	"github.com/haierkeys/fast-note-sync-service/internal/service"
	servicemocks "github.com/haierkeys/fast-note-sync-service/internal/service/mocks"
	"github.com/haierkeys/fast-note-sync-service/pkg/code"
	"github.com/haierkeys/fast-note-sync-service/pkg/util"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

type legacyNoteEnv struct {
	svc  service.NoteService
	repo domain.NoteRepository
	db   *gorm.DB
}

func newLegacyNoteEnv(t *testing.T) *legacyNoteEnv {
	t.Helper()
	t.Chdir(t.TempDir())
	require.NoError(t, os.MkdirAll(filepath.Join("storage", "database"), 0755))
	dbPath := filepath.Join("storage", "database", "db.sqlite3")
	db, err := gorm.Open(sqlite.Open(dbPath), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })
	cfg := &config.DatabaseConfig{Type: "sqlite", Path: dbPath, EnableWriteQueue: util.Ptr(false)}
	daoInst := dao.New(db, context.Background(),
		dao.WithConfig(cfg), dao.WithUserDatabaseConfig(cfg), dao.WithLogger(zap.NewNop()),
		dao.WithBleveManager(dao.NewBleveManager(util.Ptr(false), util.Ptr(false), zap.NewNop())))
	t.Cleanup(func() { daoInst.CleanupConnections(-time.Second) })

	noteRepo := dao.NewNoteRepository(daoInst)
	vaultSvc := new(servicemocks.MockVaultService)
	vaultSvc.On("MustGetID", mock.Anything, int64(1), "vault").Return(int64(1), nil).Maybe()
	vaultSvc.On("UpdateFileStats", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(nil).Maybe()
	vaultSvc.On("UpdateNoteStats", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(nil).Maybe()
	folderSvc := new(servicemocks.MockFolderService)
	folderSvc.On("SyncResourceFID", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(nil).Maybe()
	shareRepo := new(domainmocks.MockUserShareRepository)
	shareRepo.On("UpdateStatusByRes", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(nil).Maybe()

	svc := service.NewNoteService(nil, noteRepo, nil, nil, nil, shareRepo, nil, vaultSvc, folderSvc, nil, nil, nil, nil)
	t.Cleanup(func() { time.Sleep(10 * time.Millisecond) })
	return &legacyNoteEnv{svc: svc, repo: noteRepo, db: daoInst.ResolveDB("user_1")}
}

// seedLegacy creates a non-BMP note and rewrites its stored hash to the old
// codepoint scheme (and optionally updated_timestamp=0 to mimic pre-migration rows).
func (e *legacyNoteEnv) seedLegacy(t *testing.T, path, content string, rewriteHash bool) *dto.NoteDTO {
	t.Helper()
	canonical := util.EncodeHash32(content)
	_, created, err := e.svc.ModifyOrCreate(context.Background(), 1, &dto.NoteModifyOrCreateRequest{
		Vault: "vault", Path: path, PathHash: util.EncodeHash32(path),
		Content: content, ContentHash: canonical, Ctime: 1000, Mtime: 1000,
	}, false)
	require.NoError(t, err)
	if rewriteHash {
		legacy := util.EncodeHash32Codepoint(content)
		require.NotEqual(t, canonical, legacy, "测试正文必须让码点哈希与 UTF-16 哈希不同")
		require.NoError(t, e.db.Model(&model.Note{}).Where("id = ?", created.ID).Updates(map[string]interface{}{
			"content_hash":      legacy,
			"updated_timestamp": 0,
		}).Error)
	}
	note, err := e.repo.GetByPathHashAndPath(context.Background(), util.EncodeHash32(path), path, 1, 1)
	require.NoError(t, err)
	return &dto.NoteDTO{
		ID: note.ID, Path: note.Path, PathHash: note.PathHash,
		Content: note.Content, ContentHash: note.ContentHash, Revision: note.Revision,
		Mtime: note.Mtime, Ctime: note.Ctime,
	}
}

func TestLegacyNonBMP_MirrorManifestReportsCanonicalHash(t *testing.T) {
	env := newLegacyNoteEnv(t)
	ctx := context.Background()
	path := "notes/emoji.md"
	content := "旧 CLI 表情 😀🚀 正文"
	canonical := util.EncodeHash32(content)
	legacy := util.EncodeHash32Codepoint(content)
	require.NotEqual(t, canonical, legacy)

	seeded := env.seedLegacy(t, path, content, true)
	require.Equal(t, legacy, seeded.ContentHash)

	rows, err := env.svc.ListByLastTime(ctx, 1, &dto.NoteSyncRequest{
		Vault: "vault", LastTime: -1, MirrorInventory: true,
	})
	require.NoError(t, err)
	var matched *dto.NoteDTO
	for _, row := range rows {
		if row.Path == path {
			matched = row
			break
		}
	}
	require.NotNil(t, matched, "镜像清单必须包含 updated_timestamp=0 的旧行")
	require.Equal(t, canonical, matched.ContentHash, "清单必须返回规范 UTF-16 哈希")
	require.Empty(t, matched.Content, "清单规范化不得暴露正文")
	require.Equal(t, seeded.Revision, matched.Revision)

	// 读取清单不应偷偷改写库内旧哈希（写入由条件写/对账触发）。
	stored, err := env.repo.GetByPathHashAndPath(ctx, util.EncodeHash32(path), path, 1, 1)
	require.NoError(t, err)
	require.Equal(t, legacy, stored.ContentHash)

	// 仅镜像入口需要校正，普通请求不能用时间戳触发全库正文读取。
	rows, err = env.svc.ListByLastTime(ctx, 1, &dto.NoteSyncRequest{Vault: "vault", LastTime: -1})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, legacy, rows[0].ContentHash)
	mask := uint64(1) << util.MirrorPathBucket(path)
	rows, err = env.svc.ListByLastTime(ctx, 1, &dto.NoteSyncRequest{Vault: "vault", LastTime: -1, MirrorInventory: true, MirrorBuckets: ^mask})
	require.NoError(t, err)
	require.Empty(t, rows)
	rows, err = env.svc.ListByLastTime(ctx, 1, &dto.NoteSyncRequest{Vault: "vault", LastTime: -1, MirrorInventory: true, MirrorBuckets: mask})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, canonical, rows[0].ContentHash)
}

func TestLegacyNonBMP_ConditionalDeleteMatchesCanonicalHash(t *testing.T) {
	env := newLegacyNoteEnv(t)
	ctx := context.Background()
	content := "删除校验 😀"

	t.Run("rejects wrong base hash and reports canonical server hash", func(t *testing.T) {
		path := "delete/wrong.md"
		seeded := env.seedLegacy(t, path, content, true)
		_, err := env.svc.Delete(ctx, 1, &dto.NoteDeleteRequest{
			Vault: "vault", Path: path, PathHash: util.EncodeHash32(path),
			Baseline: &dto.BaselineCommit{
				HasBase: true, BaseHash: "wrong-hash", BaseRevision: seeded.Revision,
			},
		})
		require.Error(t, err)
		var conflict *dto.BaselineConflictError
		require.True(t, errors.As(err, &conflict), "实际 %v", err)
		require.Equal(t, dto.SyncConflictReasonLocalDeleted, conflict.Reason)
		require.Equal(t, util.EncodeHash32(content), conflict.ServerHash)
		still, err := env.repo.GetByPathHashAndPath(ctx, util.EncodeHash32(path), path, 1, 1)
		require.NoError(t, err)
		require.Equal(t, domain.NoteActionCreate, still.Action)
	})

	for _, tc := range []struct {
		name     string
		path     string
		baseHash func(string) string
	}{
		{"accepts canonical base hash", "delete/canonical.md", func(c string) string { return util.EncodeHash32(c) }},
		{"accepts legacy base hash from old CLI", "delete/legacy.md", func(c string) string { return util.EncodeHash32Codepoint(c) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			seeded := env.seedLegacy(t, tc.path, content, true)
			got, err := env.svc.Delete(ctx, 1, &dto.NoteDeleteRequest{
				Vault: "vault", Path: tc.path, PathHash: util.EncodeHash32(tc.path),
				Baseline: &dto.BaselineCommit{
					HasBase: true, BaseHash: tc.baseHash(content), BaseRevision: seeded.Revision,
				},
			})
			require.NoError(t, err)
			require.NotNil(t, got)
			row, err := env.repo.GetAllByPathHashAndPath(ctx, util.EncodeHash32(tc.path), tc.path, 1, 1)
			require.NoError(t, err)
			require.Equal(t, domain.NoteActionDelete, row.Action)
		})
	}
}

func TestLegacyNonBMP_ConditionalWriteUsesCanonicalHash(t *testing.T) {
	env := newLegacyNoteEnv(t)
	ctx := context.Background()
	content := "条件写入 😀"
	canonical := util.EncodeHash32(content)

	t.Run("active legacy row updates to canonical hash with matching revision", func(t *testing.T) {
		path := "write/active.md"
		seeded := env.seedLegacy(t, path, content, true)
		newContent := content + " 新版"
		newHash := util.EncodeHash32(newContent)
		_, dtoRes, err := env.svc.ModifyOrCreate(ctx, 1, &dto.NoteModifyOrCreateRequest{
			Vault: "vault", Path: path, PathHash: util.EncodeHash32(path),
			Content: newContent, ContentHash: newHash, Ctime: 1000, Mtime: 2000,
			Baseline: &dto.BaselineCommit{HasBase: true, BaseHash: canonical, BaseRevision: seeded.Revision},
		}, false)
		require.NoError(t, err)
		require.Equal(t, newHash, dtoRes.ContentHash)
		row, err := env.repo.GetByPathHashAndPath(ctx, util.EncodeHash32(path), path, 1, 1)
		require.NoError(t, err)
		require.Equal(t, newHash, row.ContentHash)
		require.Equal(t, domain.NoteActionModify, row.Action)
	})

	t.Run("old CLI idempotent write with legacy hash realigns to canonical", func(t *testing.T) {
		path := "write/idempotent.md"
		seeded := env.seedLegacy(t, path, content, true)
		legacy := util.EncodeHash32Codepoint(content)
		_, dtoRes, err := env.svc.ModifyOrCreate(ctx, 1, &dto.NoteModifyOrCreateRequest{
			Vault: "vault", Path: path, PathHash: util.EncodeHash32(path),
			Content: content, ContentHash: legacy, Ctime: 1000, Mtime: 1000,
			Baseline: &dto.BaselineCommit{HasBase: true, BaseHash: canonical, BaseRevision: seeded.Revision},
		}, true)
		require.NoError(t, err)
		require.Equal(t, canonical, dtoRes.ContentHash)
		row, err := env.repo.GetByPathHashAndPath(ctx, util.EncodeHash32(path), path, 1, 1)
		require.NoError(t, err)
		require.Equal(t, canonical, row.ContentHash)
	})

	t.Run("CAS conflict treats legacy client base hash as canonical", func(t *testing.T) {
		path := "write/conflict.md"
		seeded := env.seedLegacy(t, path, content, false) // stored canonical
		// Simulate another device moving the revision without changing the body.
		require.NoError(t, env.db.Model(&model.Note{}).Where("id = ?", seeded.ID).
			Update("revision", "moved-revision").Error)
		legacyBase := util.EncodeHash32Codepoint(content)
		newContent := content + " 竞争"
		_, _, err := env.svc.ModifyOrCreate(ctx, 1, &dto.NoteModifyOrCreateRequest{
			Vault: "vault", Path: path, PathHash: util.EncodeHash32(path),
			Content: newContent, ContentHash: util.EncodeHash32(newContent), Ctime: 1000, Mtime: 2000,
			Baseline: &dto.BaselineCommit{
				HasBase: true, BaseHash: legacyBase, BaseRevision: seeded.Revision,
			},
		}, false)
		require.Error(t, err)
		var conflict *dto.BaselineConflictError
		require.True(t, errors.As(err, &conflict), "实际 %v", err)
		require.Equal(t, dto.BaselineRejectRevisionMoved, conflict.Reason,
			"旧 CLI 的码点 baseHash 与规范服务端哈希一致时，不能误报双方都改")
		require.Equal(t, "moved-revision", conflict.ServerRevision)
		require.Equal(t, canonical, conflict.ServerHash)
	})

	t.Run("tombstone conflict and stale revive honor canonical hash", func(t *testing.T) {
		path := "write/tombstone.md"
		env.seedLegacy(t, path, content, true)
		_, err := env.svc.Delete(ctx, 1, &dto.NoteDeleteRequest{
			Vault: "vault", Path: path, PathHash: util.EncodeHash32(path),
		})
		require.NoError(t, err)
		tomb, err := env.repo.GetAllByPathHashAndPath(ctx, util.EncodeHash32(path), path, 1, 1)
		require.NoError(t, err)
		require.Equal(t, domain.NoteActionDelete, tomb.Action)
		tombRev := tomb.Revision

		_, _, err = env.svc.ModifyOrCreate(ctx, 1, &dto.NoteModifyOrCreateRequest{
			Vault: "vault", Path: path, PathHash: util.EncodeHash32(path),
			Content: content, ContentHash: canonical, Ctime: 1000, Mtime: 1000,
			Baseline: &dto.BaselineCommit{HasBase: true, BaseHash: canonical, BaseRevision: tombRev},
		}, false)
		require.Error(t, err)
		var conflict *dto.BaselineConflictError
		require.True(t, errors.As(err, &conflict), "实际 %v", err)
		require.Equal(t, dto.BaselineRejectRemoteDeleted, conflict.Reason)
		require.Equal(t, canonical, conflict.ServerHash, "墓碑冲突载荷也必须给规范哈希")

		_, _, err = env.svc.ModifyOrCreate(ctx, 1, &dto.NoteModifyOrCreateRequest{
			Vault: "vault", Path: path, PathHash: util.EncodeHash32(path),
			Content: content, ContentHash: canonical, Ctime: 1000, Mtime: 1000,
			Baseline: &dto.BaselineCommit{
				HasBase: true, BaseHash: canonical, BaseRevision: tombRev, IsConflictResolved: true,
			},
		}, false)
		require.ErrorIs(t, err, code.ErrorStaleReviveRejected,
			"旧 CLI 写入的墓碑行与规范哈希同内容重报也必须按陈旧复活拦截")
		still, err := env.repo.GetAllByPathHashAndPath(ctx, util.EncodeHash32(path), path, 1, 1)
		require.NoError(t, err)
		require.Equal(t, domain.NoteActionDelete, still.Action)
		require.Equal(t, tombRev, still.Revision)
	})
}

func TestLegacyNonBMP_RejectedConditionalWritePreservesStoredHash(t *testing.T) {
	env := newLegacyNoteEnv(t)
	ctx := context.Background()
	content := "条件写冲突 😀"
	legacy := util.EncodeHash32Codepoint(content)
	canonical := util.EncodeHash32(content)
	require.NotEqual(t, canonical, legacy)

	path := "write/rejected-legacy.md"
	seeded := env.seedLegacy(t, path, content, true)
	require.Equal(t, legacy, seeded.ContentHash)

	movedRev := "p06-moved-revision"
	require.NoError(t, env.db.Model(&model.Note{}).Where("id = ?", seeded.ID).
		Update("revision", movedRev).Error)
	before, err := env.repo.GetAllByPathHashAndPath(ctx, util.EncodeHash32(path), path, 1, 1)
	require.NoError(t, err)

	newContent := content + " 竞争 🚀"
	_, _, err = env.svc.ModifyOrCreate(ctx, 1, &dto.NoteModifyOrCreateRequest{
		Vault: "vault", Path: path, PathHash: util.EncodeHash32(path),
		Content: newContent, ContentHash: util.EncodeHash32(newContent), Ctime: 1000, Mtime: 2000,
		Baseline: &dto.BaselineCommit{HasBase: true, BaseHash: legacy, BaseRevision: seeded.Revision},
	}, false)
	require.Error(t, err)
	var conflict *dto.BaselineConflictError
	require.True(t, errors.As(err, &conflict), "实际 %v", err)
	require.Equal(t, dto.BaselineRejectRevisionMoved, conflict.Reason)
	require.Equal(t, movedRev, conflict.ServerRevision)
	require.Equal(t, canonical, conflict.ServerHash)

	after, err := env.repo.GetAllByPathHashAndPath(ctx, util.EncodeHash32(path), path, 1, 1)
	require.NoError(t, err)
	require.Equal(t, legacy, after.ContentHash, "530 条件写冲突不得重写库内旧码点哈希")
	require.Equal(t, movedRev, after.Revision)
	require.Equal(t, before.Action, after.Action)
	require.Equal(t, before.Content, after.Content)
	require.Equal(t, before.UpdatedTimestamp, after.UpdatedTimestamp)
}

func TestLegacyNonBMP_UpdateCheckWithDifferentContentDoesNotRealign(t *testing.T) {
	env := newLegacyNoteEnv(t)
	ctx := context.Background()
	content := "检查旧哈希 😀"
	legacy := util.EncodeHash32Codepoint(content)
	require.NotEqual(t, util.EncodeHash32(content), legacy)

	path := "check/legacy.md"
	seeded := env.seedLegacy(t, path, content, true)
	newContent := content + " 新版本 🚀"
	mode, _, noteDTO, err := env.svc.UpdateCheckWithNote(ctx, 1, &dto.NoteUpdateCheckRequest{
		Vault: "vault", Path: path, PathHash: util.EncodeHash32(path),
		ContentHash: util.EncodeHash32(newContent), Ctime: 1000, Mtime: 2000,
	})
	require.NoError(t, err)
	require.Equal(t, "UpdateContent", mode)
	require.NotNil(t, noteDTO)
	require.Equal(t, util.EncodeHash32(content), noteDTO.ContentHash, "调用方仍应拿到规范视图")
	row, err := env.repo.GetAllByPathHashAndPath(ctx, util.EncodeHash32(path), path, 1, 1)
	require.NoError(t, err)
	require.Equal(t, legacy, row.ContentHash, "内容不同的更新预检不得改写库内旧码点哈希")
	require.Equal(t, seeded.Revision, row.Revision)
}
