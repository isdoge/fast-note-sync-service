package service

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/glebarez/sqlite"
	"github.com/haierkeys/fast-note-sync-service/internal/config"
	"github.com/haierkeys/fast-note-sync-service/internal/dao"
	"github.com/haierkeys/fast-note-sync-service/internal/domain"
	"github.com/haierkeys/fast-note-sync-service/internal/dto"
	pkgapp "github.com/haierkeys/fast-note-sync-service/pkg/app"
	"github.com/haierkeys/fast-note-sync-service/pkg/util"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

type stubVaultServiceForSettingHistory struct {
	VaultService
	vaultID int64
}

func (s *stubVaultServiceForSettingHistory) MustGetID(_ context.Context, _ int64, _ string) (int64, error) {
	return s.vaultID, nil
}

func TestSettingHistoryService_SnapshotListGetRestore(t *testing.T) {
	tmpDir := t.TempDir()
	// Run inside tmpDir so storage/vault/... writes inside test temp dir.
	origWd, err := os.Getwd()
	require.NoError(t, err)
	require.NoError(t, os.Chdir(tmpDir))
	defer func() { _ = os.Chdir(origWd) }()

	dbPath := filepath.Join(tmpDir, "db.sqlite3")
	mainDB, err := gorm.Open(sqlite.Open(dbPath), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	defer func() {
		if sqlDB, err := mainDB.DB(); err == nil {
			_ = sqlDB.Close()
		}
	}()

	dbCfg := &config.DatabaseConfig{
		Type:             "sqlite",
		Path:             dbPath,
		EnableWriteQueue: util.Ptr(false),
	}
	d := dao.New(mainDB, context.Background(),
		dao.WithConfig(dbCfg),
		dao.WithUserDatabaseConfig(dbCfg),
		dao.WithLogger(zap.NewNop()),
	)
	settingRepo := dao.NewSettingRepository(d)
	historyRepo := dao.NewSettingHistoryRepository(d)
	vaultSvc := &stubVaultServiceForSettingHistory{vaultID: 1}
	svcCfg := &ServiceConfig{}

	settingSvc := NewSettingService(settingRepo, vaultSvc, nil, svcCfg)
	settingSvc.SetSettingHistoryRepo(historyRepo)
	historySvc := NewSettingHistoryService(historyRepo, settingRepo, vaultSvc, nil, svcCfg)

	ctx := context.Background()
	const uid = int64(1)
	const cfgPath = ".obsidian/appearance.json"

	// Create v1
	_, created, err := settingSvc.WithClient("obsidianPlugin", "MacBook", "2.7.6").ModifyOrCreate(ctx, uid, &dto.SettingModifyOrCreateRequest{
		Vault:   "test",
		Path:    cfgPath,
		Content: `{"theme":"moonstone"}`,
		Mtime:   1000,
		Ctime:   1000,
	}, false)
	require.NoError(t, err)
	require.NotEmpty(t, created.Revision)

	// Update v2
	_, updated, err := settingSvc.WithClient("obsidianPlugin", "Vivo", "2.7.6").ModifyOrCreate(ctx, uid, &dto.SettingModifyOrCreateRequest{
		Vault:   "test",
		Path:    cfgPath,
		Content: `{"theme":"obsidian"}`,
		Mtime:   2000,
		Ctime:   1000,
	}, false)
	require.NoError(t, err)
	require.NotEqual(t, created.Revision, updated.Revision)

	// List histories (descending: v2 then v1)
	list, total, err := historySvc.List(ctx, uid, &dto.SettingHistoryListRequest{
		Vault: "test",
		Path:  cfgPath,
	}, &pkgapp.Pager{Page: 1, PageSize: 20})
	require.NoError(t, err)
	require.EqualValues(t, 2, total)
	require.Len(t, list, 2)
	require.EqualValues(t, 2, list[0].Version)
	require.Equal(t, "Vivo", list[0].ClientName)
	require.EqualValues(t, 1, list[1].Version)
	require.Equal(t, "MacBook", list[1].ClientName)

	// Get v2 detail includes diff from v1
	detail, err := historySvc.Get(ctx, uid, list[0].ID)
	require.NoError(t, err)
	require.Equal(t, `{"theme":"obsidian"}`, detail.Content)
	require.NotEmpty(t, detail.Diffs)

	// Restore v1 -> mints a new revision and creates v3 snapshot
	restored, err := historySvc.Restore(ctx, uid, "test", list[1].ID, "obsidianPlugin", "MacBook", "2.7.6")
	require.NoError(t, err)
	require.Equal(t, `{"theme":"moonstone"}`, restored.Content)
	require.NotEmpty(t, restored.Revision)
	require.NotEqual(t, updated.Revision, restored.Revision)

	listAfter, totalAfter, err := historySvc.List(ctx, uid, &dto.SettingHistoryListRequest{
		Vault: "test",
		Path:  cfgPath,
	}, &pkgapp.Pager{Page: 1, PageSize: 20})
	require.NoError(t, err)
	require.EqualValues(t, 3, totalAfter)
	require.EqualValues(t, 3, listAfter[0].Version)
	_ = domain.SettingActionModify
}
