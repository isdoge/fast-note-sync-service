package dao

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/haierkeys/fast-note-sync-service/internal/domain"
	"github.com/haierkeys/fast-note-sync-service/internal/model"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
)

// TestFolderRepository_Update_WritesZeroFIDAndLevel 覆盖 P1-08：目录移回根目录时
// FID=0、Level=0 属于真实状态，GORM 的 Updates(struct) 默认跳过零值，必须显式 Select。
// Moving a folder back to the root (FID=0, Level=0) must actually persist those zeros.
func TestFolderRepository_Update_WritesZeroFIDAndLevel(t *testing.T) {
	daoInst, cleanup := setupSyncWindowBatchEnv(t)
	defer cleanup()

	ctx := context.Background()
	const uid = int64(1)
	require.NoError(t, daoInst.ResolveDB("user_"+fmt.Sprint(uid)).AutoMigrate(&model.Folder{}))

	repo := NewFolderRepository(daoInst)
	created, err := repo.Create(ctx, &domain.Folder{
		VaultID: batchVaultID, Path: "parent/child", PathHash: "ph-child",
		Level: 2, FID: 42, Action: domain.FolderActionCreate,
	}, uid)
	require.NoError(t, err)
	require.NotEmpty(t, created.Revision)

	created.FID = 0
	created.Level = 0
	created.Path = "child"
	created.PathHash = "ph-root"
	updated, err := repo.Update(ctx, created, uid)
	require.NoError(t, err)
	require.Equal(t, int64(0), updated.FID)
	require.Equal(t, int64(0), updated.Level)

	got, err := repo.GetByID(ctx, created.ID, uid)
	require.NoError(t, err)
	require.Equal(t, int64(0), got.FID, "FID 必须真正写回 0，而不是被零值跳过")
	require.Equal(t, int64(0), got.Level)
	require.Equal(t, "child", got.Path)
	require.NotEqual(t, created.Revision, got.Revision)
}

// TestFolderRepository_UpdateIfRevision_WritesZeroFIDAndLevel 同一约束适用于 CAS 更新。
func TestFolderRepository_UpdateIfRevision_WritesZeroFIDAndLevel(t *testing.T) {
	daoInst, cleanup := setupSyncWindowBatchEnv(t)
	defer cleanup()

	ctx := context.Background()
	const uid = int64(1)
	require.NoError(t, daoInst.ResolveDB("user_"+fmt.Sprint(uid)).AutoMigrate(&model.Folder{}))

	repo := NewFolderRepository(daoInst)
	created, err := repo.Create(ctx, &domain.Folder{
		VaultID: batchVaultID, Path: "a/b", PathHash: "ph-ab",
		Level: 2, FID: 7, Action: domain.FolderActionCreate,
	}, uid)
	require.NoError(t, err)

	created.FID = 0
	created.Level = 0
	ok, err := repo.UpdateIfRevision(ctx, created, created.Revision, uid)
	require.NoError(t, err)
	require.True(t, ok)

	got, err := repo.GetByID(ctx, created.ID, uid)
	require.NoError(t, err)
	require.Equal(t, int64(0), got.FID)
	require.Equal(t, int64(0), got.Level)
}

// TestFolderRepository_ListByPathsMeta_IncludesTombstones 批量元数据必须包含墓碑，
// 否则窗口外的删除意图会被当成"服务端不存在"而误判。
func TestFolderRepository_ListByPathsMeta_IncludesTombstones(t *testing.T) {
	daoInst, cleanup := setupSyncWindowBatchEnv(t)
	defer cleanup()

	ctx := context.Background()
	const uid = int64(1)
	require.NoError(t, daoInst.ResolveDB("user_"+fmt.Sprint(uid)).AutoMigrate(&model.Folder{}))

	repo := NewFolderRepository(daoInst)
	_, err := repo.Create(ctx, &domain.Folder{
		VaultID: batchVaultID, Path: "live", PathHash: "ph-live", Action: domain.FolderActionCreate,
	}, uid)
	require.NoError(t, err)
	tomb, err := repo.Create(ctx, &domain.Folder{
		VaultID: batchVaultID, Path: "gone", PathHash: "ph-gone", Action: domain.FolderActionCreate,
	}, uid)
	require.NoError(t, err)
	tomb.Action = domain.FolderActionDelete
	_, err = repo.Update(ctx, tomb, uid)
	require.NoError(t, err)

	meta, err := repo.ListByPathsMeta(ctx, []string{"live", "gone", "absent"}, batchVaultID, uid)
	require.NoError(t, err)
	require.Len(t, meta, 2)
	require.Equal(t, domain.FolderActionCreate, meta["live"].Action)
	require.Equal(t, domain.FolderActionDelete, meta["gone"].Action)
	require.NotContains(t, meta, "absent")
}

// TestFolderRepository_DuplicateRowsSelectLatestTimestampThenID 验证目录重复行的
// 读取与清单统一按 (updated_timestamp, ID) 倒序选最新行。
// Duplicate folder rows must resolve to the latest (updated_timestamp, ID) everywhere.
func TestFolderRepository_DuplicateRowsSelectLatestTimestampThenID(t *testing.T) {
	daoInst, cleanup := setupSyncWindowBatchEnv(t)
	defer cleanup()

	ctx := context.Background()
	const uid = int64(1)
	vaultID := batchVaultID
	const path = "dup"
	const pathHash = "ph-dup"

	repo := NewFolderRepository(daoInst)
	rawDB := daoInst.ResolveDB("user_folder_1")
	require.NoError(t, rawDB.AutoMigrate(&model.Folder{}))

	seed := func(action domain.FolderAction, ts int64) *domain.Folder {
		created, err := repo.Create(ctx, &domain.Folder{
			VaultID: vaultID, Path: path, PathHash: pathHash,
			Action: action, UpdatedTimestamp: ts,
		}, uid)
		require.NoError(t, err)
		require.NoError(t, rawDB.Model(&model.Folder{}).Where("id = ?", created.ID).
			Update("updated_timestamp", ts).Error)
		created.UpdatedTimestamp = ts
		return created
	}
	oldRow := seed(domain.FolderActionCreate, 100)
	midRow := seed(domain.FolderActionCreate, 200)
	latestRow := seed(domain.FolderActionCreate, 200) // same timestamp, larger ID wins

	byPath, err := repo.GetByPathHashAndPath(ctx, pathHash, path, vaultID, uid)
	require.NoError(t, err)
	require.Equal(t, latestRow.ID, byPath.ID)

	byHash, err := repo.GetByPathHash(ctx, pathHash, vaultID, uid)
	require.NoError(t, err)
	require.Equal(t, latestRow.ID, byHash.ID)

	all, err := repo.GetAllByPathHashAndPath(ctx, pathHash, path, vaultID, uid)
	require.NoError(t, err)
	require.Len(t, all, 3)
	require.Equal(t, []int64{latestRow.ID, midRow.ID, oldRow.ID}, []int64{all[0].ID, all[1].ID, all[2].ID})

	listed, err := repo.ListByUpdatedTimestamp(ctx, -1, vaultID, uid)
	require.NoError(t, err)
	require.Len(t, listed, 3)
	require.Equal(t, latestRow.ID, listed[0].ID)
	require.Equal(t, midRow.ID, listed[1].ID)
	require.Equal(t, oldRow.ID, listed[2].ID)

	meta, err := repo.ListByPathsMeta(ctx, []string{path}, vaultID, uid)
	require.NoError(t, err)
	require.Equal(t, latestRow.ID, meta[path].ID)

	// Newer timestamp must beat a larger ID (e.g. older row re-created later).
	require.NoError(t, rawDB.Model(&model.Folder{}).Where("id = ?", oldRow.ID).
		Update("updated_timestamp", 300).Error)
	byPath, err = repo.GetByPathHashAndPath(ctx, pathHash, path, vaultID, uid)
	require.NoError(t, err)
	require.Equal(t, oldRow.ID, byPath.ID)
	meta, err = repo.ListByPathsMeta(ctx, []string{path}, vaultID, uid)
	require.NoError(t, err)
	require.Equal(t, oldRow.ID, meta[path].ID)
}

// TestFolderRepository_CreateIfAbsent_IsAtomicAndPreservesExisting 验证 CreateIfAbsent
// 仅在路径没有任何行时创建；已有活跃行或墓碑都原样返回、不覆盖也不复活。
// CreateIfAbsent creates only while the path has no row and never overwrites/revives.
func TestFolderRepository_CreateIfAbsent_IsAtomicAndPreservesExisting(t *testing.T) {
	daoInst, cleanup := setupSyncWindowBatchEnv(t)
	defer cleanup()

	ctx := context.Background()
	const uid = int64(1)
	vaultID := batchVaultID
	repo := NewFolderRepository(daoInst)

	created, inserted, err := repo.CreateIfAbsent(ctx, &domain.Folder{
		VaultID: vaultID, Path: "docs", PathHash: "ph-docs",
		Action: domain.FolderActionCreate, Level: 1,
	}, uid)
	require.NoError(t, err)
	require.True(t, inserted)
	require.NotEmpty(t, created.Revision)
	require.Equal(t, int64(1), created.Level)

	again, inserted, err := repo.CreateIfAbsent(ctx, &domain.Folder{
		VaultID: vaultID, Path: "docs", PathHash: "ph-docs",
		Action: domain.FolderActionDelete, Level: 99,
	}, uid)
	require.NoError(t, err)
	require.False(t, inserted)
	require.Equal(t, created.ID, again.ID)
	require.Equal(t, created.Revision, again.Revision)
	require.Equal(t, domain.FolderActionCreate, again.Action)
	require.Equal(t, int64(1), again.Level)

	// Turn the row into a tombstone and verify CreateIfAbsent does not revive it.
	tomb, err := repo.Update(ctx, &domain.Folder{
		ID: created.ID, VaultID: vaultID, Path: "docs", PathHash: "ph-docs",
		Action: domain.FolderActionDelete, Level: 1, Revision: created.Revision,
	}, uid)
	require.NoError(t, err)
	got, inserted, err := repo.CreateIfAbsent(ctx, &domain.Folder{
		VaultID: vaultID, Path: "docs", PathHash: "ph-docs",
		Action: domain.FolderActionCreate, Level: 1,
	}, uid)
	require.NoError(t, err)
	require.False(t, inserted)
	require.Equal(t, tomb.ID, got.ID)
	require.Equal(t, tomb.Revision, got.Revision)
	require.Equal(t, domain.FolderActionDelete, got.Action)

	// Missing path with a different pathHash? Same path but only one row must remain.
	rows, err := repo.ListByUpdatedTimestamp(ctx, -1, vaultID, uid)
	require.NoError(t, err)
	require.Len(t, rows, 1)
}

func TestFolderRepository_ConcurrentConditionalCreate(t *testing.T) {
	db, cleanup := setupSyncWindowBatchEnv(t)
	defer cleanup()
	repo := NewFolderRepository(db)
	type result struct {
		row      *domain.Folder
		inserted bool
		err      error
	}
	const writers = 8
	start := make(chan struct{})
	results := make(chan result, writers)
	for range writers {
		go func() {
			<-start
			row, inserted, err := repo.CreateIfAbsent(context.Background(), &domain.Folder{
				VaultID: batchVaultID, Path: "same", PathHash: "ph-same", Action: domain.FolderActionCreate,
			}, 1)
			results <- result{row, inserted, err}
		}()
	}
	close(start)
	var rows []result
	for range writers {
		rows = append(rows, <-results)
	}
	created := 0
	for _, r := range rows {
		require.NoError(t, r.err)
		require.NotNil(t, r.row)
		if r.inserted {
			created++
		}
		require.Equal(t, rows[0].row.Revision, r.row.Revision)
		require.Equal(t, rows[0].row.ID, r.row.ID)
	}
	require.Equal(t, 1, created)
}

type namedDialector struct {
	gorm.Dialector
	name string
}

func (d namedDialector) Name() string { return d.name }

type sqlRecorderLogger struct {
	stmts []string
}

func (l *sqlRecorderLogger) LogMode(gormlogger.LogLevel) gormlogger.Interface { return l }
func (l *sqlRecorderLogger) Info(context.Context, string, ...interface{})     {}
func (l *sqlRecorderLogger) Warn(context.Context, string, ...interface{})     {}
func (l *sqlRecorderLogger) Error(context.Context, string, ...interface{})    {}
func (l *sqlRecorderLogger) Trace(_ context.Context, _ time.Time, fc func() (string, int64), _ error) {
	sql, _ := fc()
	l.stmts = append(l.stmts, sql)
}

// TestFolderRepository_CreateIfAbsent_NonSQLiteDoesNotUseBeginImmediate 覆盖 High-2：
// PostgreSQL / MySQL 等方言不支持 SQLite 专有的 BEGIN IMMEDIATE，CreateIfAbsent 必须走标准事务。
func TestFolderRepository_CreateIfAbsent_NonSQLiteDoesNotUseBeginImmediate(t *testing.T) {
	for _, dialect := range []string{"postgres", "mysql"} {
		t.Run(dialect, func(t *testing.T) {
			daoInst, cleanup := setupSyncWindowBatchEnv(t)
			defer cleanup()

			recorder := &sqlRecorderLogger{}
			dbPath := fmt.Sprintf("file:%s_%s?mode=memory&cache=shared", t.Name(), dialect)
			wrapped, err := gorm.Open(namedDialector{Dialector: sqlite.Open(dbPath), name: dialect}, &gorm.Config{Logger: recorder})
			require.NoError(t, err)
			require.NoError(t, wrapped.AutoMigrate(&model.Folder{}))
			sqlDB, err := wrapped.DB()
			require.NoError(t, err)
			defer sqlDB.Close()

			const uid = int64(1)
			repo := NewFolderRepository(daoInst)
			daoInst.mu.Lock()
			daoInst.KeyDb[repo.(*folderRepository).GetKey(uid)] = newDBEntry(wrapped)
			daoInst.mu.Unlock()

			ctx := context.Background()
			first, inserted, err := repo.CreateIfAbsent(ctx, &domain.Folder{
				VaultID: batchVaultID, Path: "notes/dir", PathHash: "ph-dir",
				Level: 2, FID: 10, Action: domain.FolderActionCreate,
			}, uid)
			require.NoError(t, err)
			require.True(t, inserted)
			require.NotNil(t, first)
			require.NotEmpty(t, first.Revision)

			second, inserted2, err := repo.CreateIfAbsent(ctx, &domain.Folder{
				VaultID: batchVaultID, Path: "notes/dir", PathHash: "ph-dir",
				Level: 2, FID: 99, Action: domain.FolderActionCreate,
			}, uid)
			require.NoError(t, err)
			require.False(t, inserted2)
			require.Equal(t, first.ID, second.ID)
			require.Equal(t, first.Revision, second.Revision)

			// 墓碑行必须原样返回且不被覆盖
			tomb := &model.Folder{
				VaultID: batchVaultID, Path: "notes/deleted", PathHash: "ph-del",
				Level: 2, FID: 10, Action: string(domain.FolderActionDelete), Revision: "rev-tomb-1",
				UpdatedTimestamp: 12345,
			}
			require.NoError(t, wrapped.Create(tomb).Error)
			gotTomb, insertedTomb, err := repo.CreateIfAbsent(ctx, &domain.Folder{
				VaultID: batchVaultID, Path: "notes/deleted", PathHash: "ph-del",
				Level: 2, FID: 10, Action: domain.FolderActionCreate,
			}, uid)
			require.NoError(t, err)
			require.False(t, insertedTomb)
			require.Equal(t, tomb.ID, gotTomb.ID)
			require.Equal(t, domain.FolderActionDelete, gotTomb.Action)
			require.Equal(t, "rev-tomb-1", gotTomb.Revision)

			for _, stmt := range recorder.stmts {
				require.NotContains(t, strings.ToUpper(stmt), "BEGIN IMMEDIATE", "non-SQLite dialect must not execute BEGIN IMMEDIATE")
			}
		})
	}
}
