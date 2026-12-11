package service_test

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/haierkeys/fast-note-sync-service/internal/config"
	"github.com/haierkeys/fast-note-sync-service/internal/dao"
	"github.com/haierkeys/fast-note-sync-service/internal/domain"
	"github.com/haierkeys/fast-note-sync-service/internal/dto"
	"github.com/haierkeys/fast-note-sync-service/internal/service"
	"github.com/haierkeys/fast-note-sync-service/pkg/code"
	"github.com/haierkeys/fast-note-sync-service/pkg/util"
	"github.com/haierkeys/fast-note-sync-service/pkg/workerpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

type recordedBroadcast struct {
	uid    int64
	action string
	code   *code.Code
}

type testBroadcaster struct {
	mu     sync.Mutex
	events []recordedBroadcast
}

func (b *testBroadcaster) BroadcastToUser(uid int64, c *code.Code, action string) {
	b.mu.Lock()
	b.events = append(b.events, recordedBroadcast{uid: uid, action: action, code: c})
	b.mu.Unlock()
}

func (b *testBroadcaster) actions() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]string, 0, len(b.events))
	for _, ev := range b.events {
		out = append(out, ev.action)
	}
	return out
}

func (b *testBroadcaster) reset() {
	b.mu.Lock()
	b.events = nil
	b.mu.Unlock()
}

type nativeDirIntegrationEnv struct {
	root       string
	cfg        config.NativeDirectoryConfig
	vault      *domain.Vault
	vaultSvc   service.VaultService
	folderSvc  service.FolderService
	noteSvc    service.NoteService
	fileSvc    service.FileService
	settingSvc service.SettingService
	svc        service.NativeDirectoryService
	bcast      *testBroadcaster
	repo       domain.NativeDirRepository
	noteRepo   domain.NoteRepository
}

func newNativeDirIntegrationEnv(t *testing.T) *nativeDirIntegrationEnv {
	t.Helper()
	t.Chdir(t.TempDir())
	require.NoError(t, os.MkdirAll(filepath.Join("storage", "database"), 0o755))
	require.NoError(t, os.MkdirAll(filepath.Join("storage", "temp"), 0o755))

	root := t.TempDir()
	dbPath := filepath.Join("storage", "database", "db.sqlite3")
	db, err := gorm.Open(sqlite.Open(dbPath), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })

	dbCfg := &config.DatabaseConfig{Type: "sqlite", Path: dbPath, EnableWriteQueue: util.Ptr(false)}
	logger := zap.NewNop()
	d := dao.New(db, context.Background(),
		dao.WithConfig(dbCfg),
		dao.WithUserDatabaseConfig(dbCfg),
		dao.WithLogger(logger),
		dao.WithBleveManager(dao.NewBleveManager(util.Ptr(false), util.Ptr(false), logger)),
	)
	t.Cleanup(func() { d.CleanupConnections(-time.Second) })

	wp := workerpool.New(&workerpool.Config{MaxWorkers: 4, QueueSize: 64}, logger)
	t.Cleanup(func() { _ = wp.Shutdown(context.Background()) })

	vaultRepo := dao.NewVaultRepository(d)
	noteRepo := dao.NewNoteRepository(d)
	fileRepo := dao.NewFileRepository(d)
	folderRepo := dao.NewFolderRepository(d)
	settingRepo := dao.NewSettingRepository(d)
	noteHistoryRepo := dao.NewNoteHistoryRepository(d)
	noteLinkRepo := dao.NewNoteLinkRepository(d)
	noteTagRepo := dao.NewNoteTagRepository(d)
	shareRepo := dao.NewUserShareRepository(d)
	backupRepo := dao.NewBackupRepository(d)
	gitRepo := dao.NewGitSyncRepository(d)
	syncLogRepo := dao.NewSyncLogRepository(d)
	ftsRepo := dao.NewNoteFTSRepository(d)
	userRepo := dao.NewUserRepository(d)
	nativeDirRepo := dao.NewNativeDirRepository(d)

	vaultSvc := service.NewVaultService(vaultRepo, noteRepo, fileRepo, folderRepo, syncLogRepo, noteHistoryRepo, noteLinkRepo, settingRepo, ftsRepo, shareRepo, gitRepo, backupRepo, logger)
	syncLogSvc := service.NewSyncLogService(syncLogRepo, logger)
	svcCfg := &service.ServiceConfig{
		App: service.AppServiceConfig{
			SoftDeleteRetentionTime: "7d",
			HistoryKeepVersions:     util.Ptr(5),
			HistorySaveDelay:        "1s",
		},
	}
	folderSvc := service.NewFolderService(folderRepo, noteRepo, fileRepo, vaultSvc, nil, nil, syncLogSvc, wp)
	noteSvc := service.NewNoteService(userRepo, noteRepo, noteLinkRepo, noteTagRepo, fileRepo, shareRepo, noteHistoryRepo, vaultSvc, folderSvc, nil, nil, syncLogSvc, svcCfg)
	fileSvc := service.NewFileService(userRepo, fileRepo, noteRepo, vaultSvc, folderSvc, nil, nil, syncLogSvc, svcCfg)
	settingSvc := service.NewSettingService(settingRepo, vaultSvc, syncLogSvc, svcCfg)

	enabled := true
	env := &nativeDirIntegrationEnv{
		root: root,
		cfg: config.NativeDirectoryConfig{
			Enabled:                  &enabled,
			AllowedRoots:             []string{root},
			DebounceSeconds:          1,
			ReconcileIntervalMinutes: 10,
			MaxDeletionsPerCycle:     50,
			MaxDeletionPercent:       20,
		},
		vaultSvc:   vaultSvc,
		folderSvc:  folderSvc,
		noteSvc:    noteSvc,
		fileSvc:    fileSvc,
		settingSvc: settingSvc,
		bcast:      &testBroadcaster{},
		repo:       nativeDirRepo,
		noteRepo:   noteRepo,
	}

	vault, err := vaultSvc.GetOrCreate(context.Background(), 1, "Main")
	require.NoError(t, err)
	env.vault = vault

	env.svc = service.NewNativeDirectoryService(
		nativeDirRepo,
		vaultSvc,
		noteSvc,
		fileSvc,
		folderSvc,
		settingSvc,
		logger,
		func() config.NativeDirectoryConfig { return env.cfg },
		func(v bool) error { env.cfg.Enabled = &v; return nil },
		filepath.Join("storage", "temp"),
	)
	env.svc.SetBroadcaster(env.bcast)
	require.NoError(t, env.svc.Start(context.Background()))
	t.Cleanup(func() { _ = env.svc.Shutdown(context.Background()) })
	return env
}

func (e *nativeDirIntegrationEnv) waitIdle(t *testing.T, id uint64) *dto.NativeDirectoryMappingView {
	t.Helper()
	var view *dto.NativeDirectoryMappingView
	require.Eventually(t, func() bool {
		v, err := e.svc.GetMapping(context.Background(), id)
		if err != nil {
			return false
		}
		view = v
		return v.PendingCount == 0 && (v.Status == domain.NativeDirStatusIdle || v.Status == domain.NativeDirStatusPaused || v.Status == domain.NativeDirStatusError)
	}, 8*time.Second, 80*time.Millisecond)
	return view
}

func TestNativeDirIntegration_AdoptSyncHookAndDeletes(t *testing.T) {
	env := newNativeDirIntegrationEnv(t)
	ctx := context.Background()

	// Seed server vault: CJK/emoji note, binary file, folder, setting, plus extra notes so 1 deletion stays <20%.
	cjkBody := "# 你好 🚀\n第一行\n"
	_, _, err := env.noteSvc.ModifyOrCreate(ctx, 1, &dto.NoteModifyOrCreateRequest{
		Vault: env.vault.Name, Path: "笔记/你好.md", PathHash: util.EncodeHash32("笔记/你好.md"),
		Content: cjkBody, ContentHash: util.EncodeHash32(cjkBody), Ctime: 1000, Mtime: 1000,
	}, false)
	require.NoError(t, err)

	for _, name := range []string{"k1.md", "k2.md", "k3.md", "k4.md", "k5.md"} {
		body := "body-" + name
		_, _, err = env.noteSvc.ModifyOrCreate(ctx, 1, &dto.NoteModifyOrCreateRequest{
			Vault: env.vault.Name, Path: name, PathHash: util.EncodeHash32(name),
			Content: body, ContentHash: util.EncodeHash32(body), Ctime: 1000, Mtime: 1000,
		}, false)
		require.NoError(t, err)
	}

	tmpBin := filepath.Join(t.TempDir(), "pic.bin")
	binBytes := []byte{0x00, 0x01, 0xfe, 0xff, 'F', 'N', 'S'}
	require.NoError(t, os.WriteFile(tmpBin, binBytes, 0o644))
	_, _, err = env.fileSvc.UpdateOrCreate(ctx, 1, &dto.FileUpdateRequest{
		Vault: env.vault.Name, Path: "assets/pic.bin", PathHash: util.EncodeHash32("assets/pic.bin"),
		ContentHash: util.EncodeHash32Bytes(binBytes), SavePath: tmpBin, Size: int64(len(binBytes)), Ctime: 1000, Mtime: 1000,
	}, false)
	require.NoError(t, err)

	_, err = env.folderSvc.UpdateOrCreate(ctx, 1, &dto.FolderCreateRequest{
		Vault: env.vault.Name, Path: "空目录", PathHash: util.EncodeHash32("空目录"),
	})
	require.NoError(t, err)

	settingBytes := []byte(`{"theme":"dark"}`)
	_, _, err = env.settingSvc.ModifyOrCreate(ctx, 1, &dto.SettingModifyOrCreateRequest{
		Vault: env.vault.Name, Path: ".obsidian/app.json", PathHash: util.EncodeHash32(".obsidian/app.json"),
		Content: util.EncodeSettingContentBytes(settingBytes), ContentHash: util.EncodeHash32Bytes(settingBytes), Ctime: 1000, Mtime: 1000,
	}, false)
	require.NoError(t, err)

	mirrorDir := filepath.Join(env.root, "vault-mirror")
	require.NoError(t, os.MkdirAll(mirrorDir, 0o755))
	localSeed := "本地新建 📝\n"
	require.NoError(t, os.WriteFile(filepath.Join(mirrorDir, "local-seed.md"), []byte(localSeed), 0o644))

	created, err := env.svc.CreateMapping(ctx, &dto.NativeDirectoryMappingRequest{
		Name:            "main",
		UID:             1,
		VaultID:         env.vault.ID,
		Root:            env.root,
		RelativePath:    "vault-mirror",
		Mode:            domain.NativeDirModeBidirectional,
		IncludeNotes:    util.Ptr(true),
		IncludeFiles:    util.Ptr(true),
		IncludeFolders:  util.Ptr(true),
		IncludeSettings: util.Ptr(true),
		Enabled:         util.Ptr(false),
	})
	require.NoError(t, err)
	assert.False(t, created.Initialized)
	assert.Equal(t, env.vault.Name, created.VaultName)

	// Read-only scan works even before adoption and touches nothing on disk.
	scanRes, err := env.svc.Action(ctx, created.ID, service.NativeDirectoryActionScan)
	require.NoError(t, err)
	require.NotNil(t, scanRes.Preview)
	assert.GreaterOrEqual(t, scanRes.Preview.RemoteOnlyCount, 7)
	assert.Equal(t, 1, scanRes.Preview.LocalOnlyCount)
	_, statErr := os.Stat(filepath.Join(mirrorDir, "笔记/你好.md"))
	assert.True(t, os.IsNotExist(statErr))

	// Adopt creates baseline + marker.
	adoptRes, err := env.svc.Action(ctx, created.ID, service.NativeDirectoryActionAdopt)
	require.NoError(t, err)
	assert.True(t, adoptRes.Mapping.Initialized)
	assert.True(t, adoptRes.Mapping.SyncedCountsAvailable, "a successful real query with a zero baseline must still be available")
	assert.Equal(t, int64(0), adoptRes.Mapping.SyncedFileCount)
	_, err = os.Stat(filepath.Join(mirrorDir, ".fns-native-dir", "marker.json"))
	require.NoError(t, err)

	// Changing target path/uid/vault after Initialized must be refused.
	_, err = env.svc.UpdateMapping(ctx, created.ID, &dto.NativeDirectoryMappingRequest{
		Name: "main", UID: 1, VaultID: env.vault.ID, Root: env.root, RelativePath: "other-dir",
		Mode: domain.NativeDirModeBidirectional, Enabled: util.Ptr(false),
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "already initialized")

	// Enable triggers full round-trip reconcile.
	_, err = env.svc.Action(ctx, created.ID, service.NativeDirectoryActionEnable)
	require.NoError(t, err)
	view := env.waitIdle(t, created.ID)
	assert.Equal(t, domain.NativeDirStatusIdle, view.Status)
	assert.Equal(t, int64(0), view.ConflictCount, "lastError=%s", view.LastError)
	assert.True(t, view.SyncedCountsAvailable)
	assert.Equal(t, int64(7), view.SyncedNoteCount)
	assert.Equal(t, int64(1), view.SyncedAttachmentCount)
	assert.Equal(t, int64(1), view.SyncedSettingCount)
	assert.GreaterOrEqual(t, view.SyncedFolderCount, int64(1))
	assert.Equal(t, view.SyncedNoteCount+view.SyncedAttachmentCount+view.SyncedSettingCount, view.SyncedFileCount)

	gotNote, err := os.ReadFile(filepath.Join(mirrorDir, "笔记/你好.md"))
	require.NoError(t, err)
	assert.Equal(t, cjkBody, string(gotNote))

	gotBin, err := os.ReadFile(filepath.Join(mirrorDir, "assets/pic.bin"))
	require.NoError(t, err)
	assert.Equal(t, binBytes, gotBin)

	gotSetting, err := os.ReadFile(filepath.Join(mirrorDir, ".obsidian/app.json"))
	require.NoError(t, err)
	assert.Equal(t, settingBytes, gotSetting)

	folderInfo, err := os.Stat(filepath.Join(mirrorDir, "空目录"))
	require.NoError(t, err)
	assert.True(t, folderInfo.IsDir())

	// local-seed.md should be uploaded to server.
	srvSeed, err := env.noteSvc.Get(ctx, 1, &dto.NoteGetRequest{
		Vault: env.vault.Name, Path: "local-seed.md", PathHash: util.EncodeHash32("local-seed.md"),
	})
	require.NoError(t, err)
	assert.Equal(t, localSeed, srvSeed.Content)
	assert.Contains(t, env.bcast.actions(), "NoteSyncModify")

	// Server mutation hook: updating on server triggers automatic push without manual rescan.
	env.bcast.reset()
	cjkV2 := "# 你好 🚀 v2\n已更新"
	_, _, err = env.noteSvc.ModifyOrCreate(ctx, 1, &dto.NoteModifyOrCreateRequest{
		Vault: env.vault.Name, Path: "笔记/你好.md", PathHash: util.EncodeHash32("笔记/你好.md"),
		Content: cjkV2, ContentHash: util.EncodeHash32(cjkV2), Ctime: 1000, Mtime: time.Now().UnixMilli(),
	}, false)
	require.NoError(t, err)

	require.Eventually(t, func() bool {
		b, readErr := os.ReadFile(filepath.Join(mirrorDir, "笔记/你好.md"))
		return readErr == nil && string(b) == cjkV2
	}, 8*time.Second, 100*time.Millisecond)
	env.waitIdle(t, created.ID)

	// Normal single-file delete (<20% of >=7 baseline items) deletes from server cleanly.
	require.NoError(t, os.Remove(filepath.Join(mirrorDir, "k5.md")))
	_, err = env.svc.Action(ctx, created.ID, service.NativeDirectoryActionRescan)
	require.NoError(t, err)
	view = env.waitIdle(t, created.ID)
	assert.Equal(t, domain.NativeDirStatusIdle, view.Status)
	_, err = env.noteSvc.Get(ctx, 1, &dto.NoteGetRequest{
		Vault: env.vault.Name, Path: "k5.md", PathHash: util.EncodeHash32("k5.md"),
	})
	assert.Error(t, err, "k5.md should be deleted on server")

	// Mass delete (>20%) triggers deletion guard pause without wiping server notes.
	for _, name := range []string{"k1.md", "k2.md", "k3.md"} {
		require.NoError(t, os.Remove(filepath.Join(mirrorDir, name)))
	}
	_, err = env.svc.Action(ctx, created.ID, service.NativeDirectoryActionRescan)
	require.NoError(t, err)
	view = env.waitIdle(t, created.ID)
	assert.Equal(t, domain.NativeDirStatusPaused, view.Status)
	assert.Contains(t, view.LastError, "deletion guard")
	k1, err := env.noteSvc.Get(ctx, 1, &dto.NoteGetRequest{
		Vault: env.vault.Name, Path: "k1.md", PathHash: util.EncodeHash32("k1.md"),
	})
	require.NoError(t, err)
	assert.Equal(t, "body-k1.md", k1.Content)
}

func TestNativeDirIntegration_ConflictsAndMountGuard(t *testing.T) {
	env := newNativeDirIntegrationEnv(t)
	ctx := context.Background()

	mirrorDir := filepath.Join(env.root, "conflict-mirror")
	require.NoError(t, os.MkdirAll(mirrorDir, 0o755))

	// Seed two notes synced across both sides, plus one tombstone note.
	for _, p := range []string{"both.md", "server.md", "keepboth.md", "remdel.md"} {
		body := "v1-" + p
		_, _, err := env.noteSvc.ModifyOrCreate(ctx, 1, &dto.NoteModifyOrCreateRequest{
			Vault: env.vault.Name, Path: p, PathHash: util.EncodeHash32(p),
			Content: body, ContentHash: util.EncodeHash32(body), Ctime: 1000, Mtime: 1000,
		}, false)
		require.NoError(t, err)
	}

	m, err := env.svc.CreateMapping(ctx, &dto.NativeDirectoryMappingRequest{
		Name: "conflicts", UID: 1, VaultID: env.vault.ID,
		Root: env.root, RelativePath: "conflict-mirror",
		Mode: domain.NativeDirModeBidirectional, Enabled: util.Ptr(true),
	})
	require.NoError(t, err)
	_, err = env.svc.Action(ctx, m.ID, service.NativeDirectoryActionAdopt)
	require.NoError(t, err)
	_, err = env.svc.Action(ctx, m.ID, service.NativeDirectoryActionEnable)
	require.NoError(t, err)
	env.waitIdle(t, m.ID)

	// Pause mapping so we can construct exact both-modified / remote-deleted divergences cleanly.
	_, err = env.svc.Action(ctx, m.ID, service.NativeDirectoryActionPause)
	require.NoError(t, err)

	// 1. Both modified: both.md, server.md, keepboth.md
	for _, p := range []string{"both.md", "server.md", "keepboth.md"} {
		srvBody := "srv-v2-" + p
		_, _, err = env.noteSvc.ModifyOrCreate(ctx, 1, &dto.NoteModifyOrCreateRequest{
			Vault: env.vault.Name, Path: p, PathHash: util.EncodeHash32(p),
			Content: srvBody, ContentHash: util.EncodeHash32(srvBody), Ctime: 1000, Mtime: 2000,
		}, false)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(filepath.Join(mirrorDir, p), []byte("loc-v2-"+p), 0o644))
	}
	// 2. Remote deleted vs local edit: remdel.md
	_, err = env.noteSvc.Delete(ctx, 1, &dto.NoteDeleteRequest{
		Vault: env.vault.Name, Path: "remdel.md", PathHash: util.EncodeHash32("remdel.md"),
	})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(mirrorDir, "remdel.md"), []byte("loc-keep-remdel"), 0o644))

	_, err = env.svc.Action(ctx, m.ID, service.NativeDirectoryActionResume)
	require.NoError(t, err)
	view := env.waitIdle(t, m.ID)
	assert.Equal(t, int64(4), view.ConflictCount)

	conflicts, err := env.svc.Conflicts(ctx, m.ID)
	require.NoError(t, err)
	byPath := map[string]*dto.NativeDirectoryConflictView{}
	for _, c := range conflicts {
		if c.State == domain.NativeDirConflictStatePending {
			byPath[c.Path] = c
		}
	}
	require.Len(t, byPath, 4)

	// Stale local edit after conflict recorded must reject keep_local with ErrorSyncConflict and refresh conflict hash.
	require.NoError(t, os.WriteFile(filepath.Join(mirrorDir, "both.md"), []byte("loc-v3-both.md"), 0o644))
	_, err = env.svc.ResolveConflict(ctx, m.ID, byPath["both.md"].ID, domain.NativeDirConflictActionKeepLocal)
	require.Error(t, err)
	assert.ErrorIs(t, err, code.ErrorSyncConflict)

	// Now resolve keep_local using fresh conflict view.
	conflicts2, err := env.svc.Conflicts(ctx, m.ID)
	require.NoError(t, err)
	for _, c := range conflicts2 {
		if c.Path == "both.md" && c.State == domain.NativeDirConflictStatePending {
			res, err := env.svc.ResolveConflict(ctx, m.ID, c.ID, domain.NativeDirConflictActionKeepLocal)
			require.NoError(t, err)
			assert.Equal(t, domain.NativeDirConflictStateResolved, res.State)
			// Re-resolving must fail.
			_, err = env.svc.ResolveConflict(ctx, m.ID, c.ID, domain.NativeDirConflictActionKeepLocal)
			require.Error(t, err)
		}
	}
	gotBothSrv, err := env.noteSvc.Get(ctx, 1, &dto.NoteGetRequest{
		Vault: env.vault.Name, Path: "both.md", PathHash: util.EncodeHash32("both.md"),
	})
	require.NoError(t, err)
	assert.Equal(t, "loc-v3-both.md", gotBothSrv.Content)

	// keep_server on server.md actually overwrites local file with server v2.
	resSrv, err := env.svc.ResolveConflict(ctx, m.ID, byPath["server.md"].ID, domain.NativeDirConflictActionKeepServer)
	require.NoError(t, err)
	assert.Equal(t, domain.NativeDirConflictStateResolved, resSrv.State)
	gotSrvLocal, err := os.ReadFile(filepath.Join(mirrorDir, "server.md"))
	require.NoError(t, err)
	assert.Equal(t, "srv-v2-server.md", string(gotSrvLocal))

	// keep_both preserves local copy and pulls server version.
	resBoth, err := env.svc.ResolveConflict(ctx, m.ID, byPath["keepboth.md"].ID, domain.NativeDirConflictActionKeepBoth)
	require.NoError(t, err)
	require.NotEmpty(t, resBoth.LocalPath)
	keptCopy, err := os.ReadFile(filepath.Join(mirrorDir, resBoth.LocalPath))
	require.NoError(t, err)
	assert.Equal(t, "loc-v2-keepboth.md", string(keptCopy))
	gotKeepBothMain, err := os.ReadFile(filepath.Join(mirrorDir, "keepboth.md"))
	require.NoError(t, err)
	assert.Equal(t, "srv-v2-keepboth.md", string(gotKeepBothMain))

	// keep_local on remote_deleted revives tombstone with local content.
	resRevive, err := env.svc.ResolveConflict(ctx, m.ID, byPath["remdel.md"].ID, domain.NativeDirConflictActionKeepLocal)
	require.NoError(t, err)
	assert.Equal(t, domain.NativeDirConflictStateResolved, resRevive.State)
	gotRevived, err := env.noteSvc.Get(ctx, 1, &dto.NoteGetRequest{
		Vault: env.vault.Name, Path: "remdel.md", PathHash: util.EncodeHash32("remdel.md"),
	})
	require.NoError(t, err)
	assert.Equal(t, "loc-keep-remdel", gotRevived.Content)

	// Deleting marker triggers mount guard pause on next rescan/resume.
	require.NoError(t, os.Remove(filepath.Join(mirrorDir, ".fns-native-dir", "marker.json")))
	_, err = env.svc.Action(ctx, m.ID, service.NativeDirectoryActionRescan)
	require.Error(t, err)
	pausedView, err := env.svc.GetMapping(ctx, m.ID)
	require.NoError(t, err)
	assert.Equal(t, domain.NativeDirStatusPaused, pausedView.Status)
	assert.Contains(t, pausedView.LastError, "mount guard")
}

func TestNativeDirSettingEmptyPathHashRegression(t *testing.T) {
	env := newNativeDirIntegrationEnv(t)
	ctx := context.Background()

	_, created, err := env.settingSvc.ModifyOrCreate(ctx, 1, &dto.SettingModifyOrCreateRequest{
		Vault:   env.vault.Name,
		Path:    ".obsidian/app.json",
		Content: "{\"strictLineBreaks\":true}\n",
	}, false)
	require.NoError(t, err)
	assert.Equal(t, util.EncodeHash32(".obsidian/app.json"), created.PathHash)

	got, err := env.settingSvc.Get(ctx, 1, &dto.SettingGetRequest{
		Vault: env.vault.Name,
		Path:  ".obsidian/app.json",
	})
	require.NoError(t, err)
	assert.Equal(t, created.ContentHash, got.ContentHash)

	mirrorDir := filepath.Join(env.root, "setting-mirror")
	require.NoError(t, os.MkdirAll(mirrorDir, 0o755))
	m, err := env.svc.CreateMapping(ctx, &dto.NativeDirectoryMappingRequest{
		Name:            "Setting Mirror",
		UID:             1,
		VaultID:         env.vault.ID,
		Path:            mirrorDir,
		Mode:            domain.NativeDirModeBidirectional,
		IncludeNotes:    util.Ptr(true),
		IncludeFiles:    util.Ptr(true),
		IncludeFolders:  util.Ptr(true),
		IncludeSettings: util.Ptr(true),
		Enabled:         util.Ptr(false),
	})
	require.NoError(t, err)
	_, err = env.svc.Action(ctx, m.ID, service.NativeDirectoryActionAdopt)
	require.NoError(t, err)
	_, err = env.svc.Action(ctx, m.ID, service.NativeDirectoryActionEnable)
	require.NoError(t, err)
	env.waitIdle(t, m.ID)

	raw, err := os.ReadFile(filepath.Join(mirrorDir, ".obsidian", "app.json"))
	require.NoError(t, err)
	assert.Equal(t, "{\"strictLineBreaks\":true}\n", string(raw))
}

func TestNativeDirLegacyCodepointNoteHashRealignAndAutoHeal(t *testing.T) {
	env := newNativeDirIntegrationEnv(t)
	ctx := context.Background()

	// 1. Seed a note holding an old FastNodeSync-CLI 0.1.0 codepoint hash in SQLite directly.
	emojiBody := "# Legacy CLI Emoji 🚀\nBody with emoji 🎉 and 中文\n"
	canonical := util.EncodeHash32(emojiBody)
	legacy := util.EncodeHash32Codepoint(emojiBody)
	require.NotEqual(t, canonical, legacy)

	legacyNote, err := env.noteRepo.Create(ctx, &domain.Note{
		VaultID:     env.vault.ID,
		Action:      domain.NoteActionCreate,
		Path:        "legacy-emoji.md",
		PathHash:    util.EncodeHash32("legacy-emoji.md"),
		Content:     emojiBody,
		ContentHash: legacy,
		Size:        int64(len(emojiBody)),
		Ctime:       1000,
		Mtime:       1000,
	}, 1)
	require.NoError(t, err)
	origUpdatedTS := legacyNote.UpdatedTimestamp
	origRevision := legacyNote.Revision

	// Also verify incoming ModifyOrCreate canonicalizes legacy codepoint hash automatically.
	emojiUploadBody := "Incoming upload 🧩\n"
	_, uploaded, err := env.noteSvc.ModifyOrCreate(ctx, 1, &dto.NoteModifyOrCreateRequest{
		Vault:       env.vault.Name,
		Path:        "uploaded-emoji.md",
		PathHash:    util.EncodeHash32("uploaded-emoji.md"),
		Content:     emojiUploadBody,
		ContentHash: util.EncodeHash32Codepoint(emojiUploadBody),
		Ctime:       1000,
		Mtime:       1000,
	}, false)
	require.NoError(t, err)
	assert.Equal(t, util.EncodeHash32(emojiUploadBody), uploaded.ContentHash)

	// 2. Empty directory materialize: must produce zero false conflicts and realign DB hash cleanly.
	freshDir := filepath.Join(env.root, "fresh-emoji-mirror")
	require.NoError(t, os.MkdirAll(freshDir, 0o755))
	m1, err := env.svc.CreateMapping(ctx, &dto.NativeDirectoryMappingRequest{
		Name:            "Fresh Emoji",
		UID:             1,
		VaultID:         env.vault.ID,
		Path:            freshDir,
		Mode:            domain.NativeDirModeBidirectional,
		IncludeNotes:    util.Ptr(true),
		IncludeFiles:    util.Ptr(true),
		IncludeFolders:  util.Ptr(true),
		IncludeSettings: util.Ptr(false),
		Enabled:         util.Ptr(false),
	})
	require.NoError(t, err)
	_, err = env.svc.Action(ctx, m1.ID, service.NativeDirectoryActionAdopt)
	require.NoError(t, err)
	_, err = env.svc.Action(ctx, m1.ID, service.NativeDirectoryActionEnable)
	require.NoError(t, err)
	v1 := env.waitIdle(t, m1.ID)
	assert.Equal(t, int64(0), v1.ConflictCount)

	diskBytes, err := os.ReadFile(filepath.Join(freshDir, "legacy-emoji.md"))
	require.NoError(t, err)
	assert.Equal(t, emojiBody, string(diskBytes))

	item1, err := env.repo.GetItem(ctx, m1.ID, "legacy-emoji.md")
	require.NoError(t, err)
	assert.Equal(t, domain.NativeDirItemStateSynced, item1.State)
	assert.Equal(t, canonical, item1.BaseHash)

	realignedRow, err := env.noteRepo.GetByID(ctx, legacyNote.ID, 1)
	require.NoError(t, err)
	assert.Equal(t, canonical, realignedRow.ContentHash)
	assert.Equal(t, origUpdatedTS, realignedRow.UpdatedTimestamp)
	assert.Equal(t, origRevision, realignedRow.Revision)

	// 3. Read-only previewScan vs self-healing reconcile for an existing pending false conflict
	//    alongside a REAL content conflict.
	healBody := "# Pending False Conflict 🌟\n"
	healCanonical := util.EncodeHash32(healBody)
	healLegacy := util.EncodeHash32Codepoint(healBody)
	require.NotEqual(t, healCanonical, healLegacy)
	healNote, err := env.noteRepo.Create(ctx, &domain.Note{
		VaultID:     env.vault.ID,
		Action:      domain.NoteActionCreate,
		Path:        "false-conflict.md",
		PathHash:    util.EncodeHash32("false-conflict.md"),
		Content:     healBody,
		ContentHash: healLegacy,
		Size:        int64(len(healBody)),
		Ctime:       1000,
		Mtime:       1000,
	}, 1)
	require.NoError(t, err)

	_, _, err = env.noteSvc.ModifyOrCreate(ctx, 1, &dto.NoteModifyOrCreateRequest{
		Vault:       env.vault.Name,
		Path:        "real-conflict.md",
		PathHash:    util.EncodeHash32("real-conflict.md"),
		Content:     "server version\n",
		ContentHash: util.EncodeHash32("server version\n"),
		Ctime:       1000,
		Mtime:       1000,
	}, false)
	require.NoError(t, err)

	healDir := filepath.Join(env.root, "heal-mirror")
	require.NoError(t, os.MkdirAll(healDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(healDir, "legacy-emoji.md"), []byte(emojiBody), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(healDir, "uploaded-emoji.md"), []byte(emojiUploadBody), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(healDir, "false-conflict.md"), []byte(healBody), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(healDir, "real-conflict.md"), []byte("local version\n"), 0o644))

	m2, err := env.svc.CreateMapping(ctx, &dto.NativeDirectoryMappingRequest{
		Name:            "Heal Mirror",
		UID:             1,
		VaultID:         env.vault.ID,
		Path:            healDir,
		Mode:            domain.NativeDirModeBidirectional,
		IncludeNotes:    util.Ptr(true),
		IncludeFiles:    util.Ptr(true),
		IncludeFolders:  util.Ptr(true),
		IncludeSettings: util.Ptr(false),
		Enabled:         util.Ptr(false),
	})
	require.NoError(t, err)

	// previewScan must recognize false-conflict.md as in_sync without mutating DB content_hash.
	scanRes, err := env.svc.Action(ctx, m2.ID, service.NativeDirectoryActionScan)
	require.NoError(t, err)
	require.NotNil(t, scanRes.Preview)
	assert.Equal(t, 3, scanRes.Preview.MatchedCount)
	assert.Equal(t, 1, scanRes.Preview.ConflictCount)
	stillLegacy, err := env.noteRepo.GetByID(ctx, healNote.ID, 1)
	require.NoError(t, err)
	assert.Equal(t, healLegacy, stillLegacy.ContentHash, "previewScan must stay read-only")

	// Simulate an already-recorded pending false conflict before running reconcile.
	require.NoError(t, env.repo.CreateConflict(ctx, &domain.NativeDirConflict{
		MappingID:  m2.ID,
		Path:       "false-conflict.md",
		Kind:       domain.NativeDirKindNote,
		Reason:     dto.SyncConflictReasonNoBaseline,
		LocalHash:  healCanonical,
		ServerHash: healLegacy,
		State:      domain.NativeDirConflictStatePending,
	}))
	require.NoError(t, env.repo.UpsertItem(ctx, &domain.NativeDirItem{
		MappingID: m2.ID,
		Path:      "false-conflict.md",
		Kind:      domain.NativeDirKindNote,
		State:     domain.NativeDirItemStateConflict,
		BaseHash:  "",
	}))

	_, err = env.svc.Action(ctx, m2.ID, service.NativeDirectoryActionAdopt)
	require.NoError(t, err)
	_, err = env.svc.Action(ctx, m2.ID, service.NativeDirectoryActionEnable)
	require.NoError(t, err)
	v2 := env.waitIdle(t, m2.ID)
	assert.Equal(t, int64(1), v2.ConflictCount, "only real-conflict.md should remain")

	conflicts2, err := env.svc.Conflicts(ctx, m2.ID)
	require.NoError(t, err)
	require.Len(t, conflicts2, 1)
	assert.Equal(t, "real-conflict.md", conflicts2[0].Path)

	healedItem, err := env.repo.GetItem(ctx, m2.ID, "false-conflict.md")
	require.NoError(t, err)
	assert.Equal(t, domain.NativeDirItemStateSynced, healedItem.State)
	assert.Equal(t, healCanonical, healedItem.BaseHash)

	healedNote, err := env.noteRepo.GetByID(ctx, healNote.ID, 1)
	require.NoError(t, err)
	assert.Equal(t, healCanonical, healedNote.ContentHash)
}
