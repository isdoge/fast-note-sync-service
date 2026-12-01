package dao

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/haierkeys/fast-note-sync-service/internal/config"
	"github.com/haierkeys/fast-note-sync-service/internal/domain"
	"github.com/haierkeys/fast-note-sync-service/pkg/util"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

// TestNativeDirRepository_UpdateMappingPersistsInitialized is the regression for
// the adoption flag not being in the Updates map: adopt() flips Initialized in
// memory, and if UpdateMapping silently drops the column the next GetMapping (or
// a restart) sees false and every enable/resume is refused.
// TestNativeDirRepository_UpdateMappingPersistsInitialized 是“接管标志未进
// Updates map”的回归测试：adopt() 只在内存里把 Initialized 置 true，若
// UpdateMapping 漏掉该列，下一次 GetMapping 或重启就会读回 false，所有
// enable/resume 都会被门禁拒绝。
func TestNativeDirRepository_UpdateMappingPersistsInitialized(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "fns-native-dir-repo-test-*")
	require.NoError(t, err)
	origWd, err := os.Getwd()
	require.NoError(t, err)
	require.NoError(t, os.Chdir(tempDir))
	require.NoError(t, os.MkdirAll(filepath.Join("storage", "database"), 0o755))

	dbPath := filepath.Join("storage", "database", "db.sqlite3")
	dbCfg := &config.DatabaseConfig{
		Type:             "sqlite",
		Path:             dbPath,
		EnableWriteQueue: util.Ptr(false),
	}
	logger := zap.NewNop()

	openDB := func() *gorm.DB {
		db, openErr := gorm.Open(sqlite.Open(dbPath), &gorm.Config{})
		require.NoError(t, openErr)
		return db
	}
	db := openDB()
	daoInst := New(db, context.Background(),
		WithConfig(dbCfg),
		WithUserDatabaseConfig(dbCfg),
		WithLogger(logger),
	)
	repo := NewNativeDirRepository(daoInst)

	cleanup := func() {
		if sqlDB, closeErr := db.DB(); closeErr == nil {
			_ = sqlDB.Close()
		}
		_ = os.Chdir(origWd)
		_ = os.RemoveAll(tempDir)
	}
	defer cleanup()

	ctx := context.Background()
	mapping := &domain.NativeDirMapping{
		Name:            "mirror",
		UID:             1,
		VaultID:         1,
		VaultName:       "vault",
		RootPath:        "/srv/mirror",
		RelativePath:    "vault",
		Path:            "/srv/mirror/vault",
		Mode:            domain.NativeDirModeBidirectional,
		IncludeNotes:    true,
		IncludeFiles:    true,
		IncludeFolders:  true,
		IncludeSettings: false,
		Enabled:         true,
		Status:          domain.NativeDirStatusIdle,
	}
	require.NoError(t, repo.CreateMapping(ctx, mapping))
	require.NotZero(t, mapping.ID)

	fresh, err := repo.GetMapping(ctx, mapping.ID)
	require.NoError(t, err)
	assert.False(t, fresh.Initialized, "a newly created mapping has no adopted baseline")

	// What adopt() does: set the flag, then persist through UpdateMapping.
	mapping.Initialized = true
	require.NoError(t, repo.UpdateMapping(ctx, mapping))

	fresh, err = repo.GetMapping(ctx, mapping.ID)
	require.NoError(t, err)
	assert.True(t, fresh.Initialized, "UpdateMapping must persist initialized")

	// Later metadata edits must not silently clear adoption.
	mapping.Name = "mirror-renamed"
	mapping.Status = domain.NativeDirStatusPaused
	require.NoError(t, repo.UpdateMapping(ctx, mapping))
	fresh, err = repo.GetMapping(ctx, mapping.ID)
	require.NoError(t, err)
	assert.True(t, fresh.Initialized, "metadata updates must preserve initialized")
	assert.Equal(t, "mirror-renamed", fresh.Name)
	assert.Equal(t, domain.NativeDirStatusPaused, fresh.Status)

	// Restart view: close the connection, reopen the same SQLite file and read
	// through a brand-new Dao/repository (no in-memory carry-over).
	sqlDB, err := db.DB()
	require.NoError(t, err)
	require.NoError(t, sqlDB.Close())

	db = openDB()
	restartedDAO := New(db, context.Background(),
		WithConfig(dbCfg),
		WithUserDatabaseConfig(dbCfg),
		WithLogger(logger),
	)
	restarted := NewNativeDirRepository(restartedDAO)
	afterRestart, err := restarted.GetMapping(ctx, mapping.ID)
	require.NoError(t, err)
	assert.True(t, afterRestart.Initialized, "initialized must survive a restart")
	assert.Equal(t, domain.NativeDirStatusPaused, afterRestart.Status)
}
