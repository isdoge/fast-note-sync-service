package service_test

// 目录重复行、条件创建/更新/删除与祖先不复活定向测试。
// Targeted tests for latest duplicate selection and atomic conditional folder writes.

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
	"github.com/haierkeys/fast-note-sync-service/internal/service"
	servicemocks "github.com/haierkeys/fast-note-sync-service/internal/service/mocks"
	"github.com/haierkeys/fast-note-sync-service/pkg/util"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

type folderBaselineEnv struct {
	svc  service.FolderService
	repo domain.FolderRepository
}

func newFolderBaselineEnv(t *testing.T) *folderBaselineEnv {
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

	repo := dao.NewFolderRepository(daoInst)
	vaultSvc := new(servicemocks.MockVaultService)
	vaultSvc.On("MustGetID", mock.Anything, int64(1), "vault").Return(int64(1), nil).Maybe()
	return &folderBaselineEnv{
		svc:  service.NewFolderService(repo, nil, nil, vaultSvc, nil, nil, nil, nil),
		repo: repo,
	}
}

func folderReq(path string, baseline *dto.BaselineCommit) *dto.FolderCreateRequest {
	return &dto.FolderCreateRequest{
		Vault: "vault", Path: path, PathHash: util.EncodeHash32(path), Baseline: baseline,
	}
}

func folderByPath(t *testing.T, repo domain.FolderRepository, path string) *domain.Folder {
	t.Helper()
	f, err := repo.GetByPathHashAndPath(context.Background(), util.EncodeHash32(path), path, 1, 1)
	require.NoError(t, err)
	return f
}

func requireFolderConflict(t *testing.T, err error, reason string) *dto.BaselineConflictError {
	t.Helper()
	require.Error(t, err)
	var conflict *dto.BaselineConflictError
	require.True(t, errors.As(err, &conflict), "应返回基线冲突错误，实际 %v", err)
	require.Equal(t, reason, conflict.Reason)
	return conflict
}

func TestFolderService_ListByUpdatedTimestamp_LatestRowWins(t *testing.T) {
	folderRepo := new(domainmocks.MockFolderRepository)
	vaultSvc := new(servicemocks.MockVaultService)
	vaultSvc.On("MustGetID", mock.Anything, int64(1), "vault").Return(int64(1), nil)
	folderRepo.On("ListByUpdatedTimestamp", mock.Anything, int64(-1), int64(1), int64(1)).
		Return([]*domain.Folder{
			{ID: 5, Path: "dup", Action: domain.FolderActionCreate, UpdatedTimestamp: 100, Revision: "old"},
			{ID: 9, Path: "dup", Action: domain.FolderActionDelete, UpdatedTimestamp: 100, Revision: "newer-id"},
			{ID: 7, Path: "newer-time", Action: domain.FolderActionCreate, UpdatedTimestamp: 200, Revision: "newer"},
			{ID: 3, Path: "newest-time", Action: domain.FolderActionCreate, UpdatedTimestamp: 300, Revision: "newest"},
		}, nil)
	svc := service.NewFolderService(folderRepo, nil, nil, vaultSvc, nil, nil, nil, nil)

	rows, err := svc.ListByUpdatedTimestamp(context.Background(), 1, "vault", -1)
	require.NoError(t, err)
	require.Len(t, rows, 3)
	require.Equal(t, "newest-time", rows[0].Path)
	require.Equal(t, "newer-time", rows[1].Path)
	require.Equal(t, "dup", rows[2].Path)
	require.Equal(t, int64(9), rows[2].ID, "同时间戳必须保留 ID 最大的行")
	require.Equal(t, "newer-id", rows[2].Revision)
}

func TestFolderService_Baseline_NoAncestorRevival(t *testing.T) {
	env := newFolderBaselineEnv(t)
	ctx := context.Background()

	_, err := env.svc.UpdateOrCreate(ctx, 1, folderReq("parent", nil))
	require.NoError(t, err)
	_, err = env.svc.Delete(ctx, 1, &dto.FolderDeleteRequest{
		Vault: "vault", Path: "parent", PathHash: util.EncodeHash32("parent"),
	})
	require.NoError(t, err)
	parent := folderByPath(t, env.repo, "parent")
	require.Equal(t, domain.FolderActionDelete, parent.Action)

	_, err = env.svc.UpdateOrCreate(ctx, 1, folderReq("parent/child", &dto.BaselineCommit{}))
	conflict := requireFolderConflict(t, err, dto.BaselineRejectRemoteDeleted)
	require.True(t, conflict.ServerDeleted)
	require.Equal(t, parent.Revision, conflict.ServerRevision)

	_, err = env.repo.GetByPathHashAndPath(ctx, util.EncodeHash32("parent/child"), "parent/child", 1, 1)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound, "已删除祖先下不得创建子目录")
	parentAfter := folderByPath(t, env.repo, "parent")
	require.Equal(t, domain.FolderActionDelete, parentAfter.Action, "祖先墓碑不得被复活")
	require.Equal(t, parent.Revision, parentAfter.Revision, "祖先墓碑行不得被无条件改写")

	// 即使已标记解决，也绝不能借机复活已删除祖先或创建中间目录。
	_, err = env.svc.UpdateOrCreate(ctx, 1, folderReq("parent/sub/leaf", &dto.BaselineCommit{
		IsConflictResolved: true, BaseRevision: "resolved-for-target",
	}))
	requireFolderConflict(t, err, dto.BaselineRejectRemoteDeleted)
	_, err = env.repo.GetByPathHashAndPath(ctx, util.EncodeHash32("parent/sub"), "parent/sub", 1, 1)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	_, err = env.repo.GetByPathHashAndPath(ctx, util.EncodeHash32("parent/sub/leaf"), "parent/sub/leaf", 1, 1)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
}

func TestFolderService_Baseline_TombstoneReviveUsesCASAndRevision(t *testing.T) {
	env := newFolderBaselineEnv(t)
	ctx := context.Background()

	_, err := env.svc.UpdateOrCreate(ctx, 1, folderReq("target", nil))
	require.NoError(t, err)
	_, err = env.svc.Delete(ctx, 1, &dto.FolderDeleteRequest{
		Vault: "vault", Path: "target", PathHash: util.EncodeHash32("target"),
	})
	require.NoError(t, err)
	tomb := folderByPath(t, env.repo, "target")
	require.Equal(t, domain.FolderActionDelete, tomb.Action)
	tombRev := tomb.Revision

	_, err = env.svc.UpdateOrCreate(ctx, 1, &dto.FolderCreateRequest{
		Vault: "vault", Path: "target", PathHash: util.EncodeHash32("target"),
		ConfirmIfActive: true,
		Baseline:        &dto.BaselineCommit{BaseRevision: tombRev},
	})
	conflict := requireFolderConflict(t, err, dto.BaselineRejectRemoteDeleted)
	require.Equal(t, tombRev, conflict.ServerRevision)
	requireFolderStillTombstone(t, env.repo, "target", tombRev)

	_, err = env.svc.UpdateOrCreate(ctx, 1, &dto.FolderCreateRequest{
		Vault: "vault", Path: "target", PathHash: util.EncodeHash32("target"),
		ConfirmIfActive: true,
		Baseline:        &dto.BaselineCommit{BaseRevision: "stale-rev", IsConflictResolved: true},
	})
	requireFolderConflict(t, err, dto.BaselineRejectRevisionMoved)
	requireFolderStillTombstone(t, env.repo, "target", tombRev)

	got, err := env.svc.UpdateOrCreate(ctx, 1, &dto.FolderCreateRequest{
		Vault: "vault", Path: "target", PathHash: util.EncodeHash32("target"),
		ConfirmIfActive: true,
		Baseline:        &dto.BaselineCommit{BaseRevision: tombRev, IsConflictResolved: true},
	})
	require.NoError(t, err)
	require.NotEqual(t, tombRev, got.Revision)
	active := folderByPath(t, env.repo, "target")
	require.Equal(t, domain.FolderActionCreate, active.Action)
	require.Equal(t, got.Revision, active.Revision)
}

// requireFolderStillTombstone is a tiny assertion helper kept local to avoid noise.
func requireFolderStillTombstone(t *testing.T, repo domain.FolderRepository, path, revision string) {
	t.Helper()
	f := folderByPath(t, repo, path)
	require.Equal(t, domain.FolderActionDelete, f.Action)
	require.Equal(t, revision, f.Revision)
}

func TestFolderService_Baseline_CreateAndDeleteConditional(t *testing.T) {
	env := newFolderBaselineEnv(t)
	ctx := context.Background()

	missing, err := env.svc.UpdateOrCreate(ctx, 1, &dto.FolderCreateRequest{
		Vault: "vault", Path: "missing", PathHash: util.EncodeHash32("missing"),
		Baseline: &dto.BaselineCommit{BaseRevision: "client-rev", HasBase: true, BaseHash: "base"},
	})
	require.Nil(t, missing)
	requireFolderConflict(t, err, dto.BaselineRejectServerMissing)
	_, err = env.repo.GetByPathHashAndPath(ctx, util.EncodeHash32("missing"), "missing", 1, 1)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)

	created, err := env.svc.UpdateOrCreate(ctx, 1, folderReq("created", nil))
	require.NoError(t, err)
	require.NotEmpty(t, created.Revision)

	active, err := env.svc.UpdateOrCreate(ctx, 1, &dto.FolderCreateRequest{
		Vault: "vault", Path: "created", PathHash: util.EncodeHash32("created"),
		ConfirmIfActive: true,
		Baseline:        &dto.BaselineCommit{BaseRevision: created.Revision},
	})
	require.NoError(t, err)
	require.True(t, active.Unchanged)
	require.Equal(t, created.Revision, active.Revision)

	_, err = env.svc.UpdateOrCreate(ctx, 1, &dto.FolderCreateRequest{
		Vault: "vault", Path: "created", PathHash: util.EncodeHash32("created"),
		Baseline: &dto.BaselineCommit{BaseRevision: "stale-active"},
	})
	requireFolderConflict(t, err, dto.BaselineRejectRevisionMoved)

	_, err = env.svc.Delete(ctx, 1, &dto.FolderDeleteRequest{
		Vault: "vault", Path: "created", PathHash: util.EncodeHash32("created"),
		Baseline: &dto.BaselineCommit{BaseRevision: "stale-delete"},
	})
	requireFolderConflict(t, err, dto.SyncConflictReasonLocalDeleted)
	require.Equal(t, domain.FolderActionCreate, folderByPath(t, env.repo, "created").Action)

	deleted, err := env.svc.Delete(ctx, 1, &dto.FolderDeleteRequest{
		Vault: "vault", Path: "created", PathHash: util.EncodeHash32("created"),
		Baseline: &dto.BaselineCommit{BaseRevision: created.Revision},
	})
	require.NoError(t, err)
	require.NotEqual(t, created.Revision, deleted.Revision)
	require.Equal(t, domain.FolderActionDelete, folderByPath(t, env.repo, "created").Action)
}

func TestFolderService_Baseline_ReviveCASRaceReportsRemoteDeleted(t *testing.T) {
	path := "Old"
	pathHash := util.EncodeHash32(path)
	first := &domain.Folder{
		ID: 1, VaultID: 1, Path: path, PathHash: pathHash,
		Action: domain.FolderActionDelete, Revision: "rev-1",
	}
	second := *first
	second.Revision = "rev-2"

	folderRepo := new(domainmocks.MockFolderRepository)
	folderRepo.On("GetByPathHashAndPath", mock.Anything, pathHash, path, int64(1), int64(1)).
		Return(first, nil).Once()
	folderRepo.On("GetByPathHashAndPath", mock.Anything, pathHash, path, int64(1), int64(1)).
		Return(&second, nil).Once()
	folderRepo.On("UpdateIfRevision", mock.Anything, mock.Anything, "rev-1", int64(1)).
		Return(false, nil).Once()

	vaultSvc := new(servicemocks.MockVaultService)
	vaultSvc.On("MustGetID", mock.Anything, int64(1), "vault").Return(int64(1), nil)
	svc := service.NewFolderService(folderRepo, nil, nil, vaultSvc, nil, nil, nil, nil)

	_, err := svc.UpdateOrCreate(context.Background(), 1, &dto.FolderCreateRequest{
		Vault: "vault", Path: path, PathHash: pathHash, ConfirmIfActive: true,
		Baseline: &dto.BaselineCommit{BaseRevision: "rev-1", IsConflictResolved: true},
	})
	conflict := requireFolderConflict(t, err, dto.BaselineRejectRemoteDeleted)
	require.Equal(t, "rev-2", conflict.ServerRevision)
	folderRepo.AssertNotCalled(t, "Update", mock.Anything, mock.Anything, mock.Anything)
}

func TestFolderService_Baseline_CreateIfAbsentRaceUsesExistingRow(t *testing.T) {
	path := "Race"
	pathHash := util.EncodeHash32(path)
	existing := &domain.Folder{
		ID: 11, VaultID: 1, Path: path, PathHash: pathHash,
		Action: domain.FolderActionDelete, Revision: "tomb-rev",
	}

	folderRepo := new(domainmocks.MockFolderRepository)
	folderRepo.On("GetByPathHashAndPath", mock.Anything, pathHash, path, int64(1), int64(1)).
		Return(nil, gorm.ErrRecordNotFound).Once()
	folderRepo.On("CreateIfAbsent", mock.Anything, mock.Anything, int64(1)).
		Return(existing, false, nil).Once()

	vaultSvc := new(servicemocks.MockVaultService)
	vaultSvc.On("MustGetID", mock.Anything, int64(1), "vault").Return(int64(1), nil)
	svc := service.NewFolderService(folderRepo, nil, nil, vaultSvc, nil, nil, nil, nil)

	_, err := svc.UpdateOrCreate(context.Background(), 1, &dto.FolderCreateRequest{
		Vault: "vault", Path: path, PathHash: pathHash,
		Baseline: &dto.BaselineCommit{},
	})
	conflict := requireFolderConflict(t, err, dto.BaselineRejectRemoteDeleted)
	require.Equal(t, "tomb-rev", conflict.ServerRevision)
	folderRepo.AssertNotCalled(t, "Update", mock.Anything, mock.Anything, mock.Anything)
	folderRepo.AssertNotCalled(t, "UpdateIfRevision", mock.Anything, mock.Anything, mock.Anything, mock.Anything)
}
