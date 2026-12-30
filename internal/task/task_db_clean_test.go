package task

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/haierkeys/fast-note-sync-service/internal/app"
	"github.com/haierkeys/fast-note-sync-service/internal/config"
	"github.com/haierkeys/fast-note-sync-service/internal/dao"
	"github.com/haierkeys/fast-note-sync-service/internal/service"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
)

func dbCleanIntPtr(v int) *int { return &v }

type dbCleanCalls struct {
	noteCleanup    []int64
	fileCleanup    []int64
	settingCleanup []int64
	historyCleanup []int64
	historyKeep    []int
	syncLogCleanup []int64
	noteDuplicate  int
	fileDuplicate  int
}

type dbCleanNoteService struct {
	service.NoteService
	calls *dbCleanCalls
}

func (s *dbCleanNoteService) CleanupByTime(_ context.Context, cutoffTime int64) error {
	s.calls.noteCleanup = append(s.calls.noteCleanup, cutoffTime)
	return nil
}

func (s *dbCleanNoteService) CleanDuplicateNotesAll(_ context.Context) error {
	s.calls.noteDuplicate++
	return nil
}

type dbCleanFileService struct {
	service.FileService
	calls *dbCleanCalls
}

func (s *dbCleanFileService) CleanupByTime(_ context.Context, cutoffTime int64) error {
	s.calls.fileCleanup = append(s.calls.fileCleanup, cutoffTime)
	return nil
}

func (s *dbCleanFileService) CleanDuplicateFilesAll(_ context.Context) error {
	s.calls.fileDuplicate++
	return nil
}

type dbCleanSettingService struct {
	service.SettingService
	calls *dbCleanCalls
}

func (s *dbCleanSettingService) CleanupByTime(_ context.Context, cutoffTime int64) error {
	s.calls.settingCleanup = append(s.calls.settingCleanup, cutoffTime)
	return nil
}

type dbCleanNoteHistoryService struct {
	service.NoteHistoryService
	calls *dbCleanCalls
}

func (s *dbCleanNoteHistoryService) CleanupByTime(_ context.Context, cutoffTime int64, keepVersions int) error {
	s.calls.historyCleanup = append(s.calls.historyCleanup, cutoffTime)
	s.calls.historyKeep = append(s.calls.historyKeep, keepVersions)
	return nil
}

type dbCleanSyncLogService struct {
	service.SyncLogService
	calls *dbCleanCalls
}

func (s *dbCleanSyncLogService) CleanupByTime(_ context.Context, cutoffTime int64) error {
	s.calls.syncLogCleanup = append(s.calls.syncLogCleanup, cutoffTime)
	return nil
}

func newDbCleanTestApp(t *testing.T, settings config.AppSettings, calls *dbCleanCalls) *app.App {
	t.Helper()
	a := app.NewTestApp(&app.Services{
		NoteService:        &dbCleanNoteService{calls: calls},
		FileService:        &dbCleanFileService{calls: calls},
		SettingService:     &dbCleanSettingService{calls: calls},
		NoteHistoryService: &dbCleanNoteHistoryService{calls: calls},
		SyncLogService:     &dbCleanSyncLogService{calls: calls},
	})
	a.Config().App = settings
	a.Infra.Dao = dao.New(nil, context.Background(), dao.WithLogger(zap.NewNop()))
	return a
}

func registeredDbCleanTask(t *testing.T, a *app.App) Task {
	t.Helper()
	var found Task
	for _, factory := range GetFactoriesWithApp() {
		candidate, err := factory(a)
		require.NoError(t, err)
		if candidate != nil && candidate.Name() == "DbCleanup" {
			found = candidate
			break
		}
	}
	return found
}

func requireDBLastCleanCutoff(t *testing.T, cutoff int64, before, after time.Time, retention time.Duration) {
	t.Helper()
	min := before.Add(-retention).UnixMilli()
	max := after.Add(-retention).UnixMilli()
	require.GreaterOrEqual(t, cutoff, min)
	require.LessOrEqual(t, cutoff, max)
}

func TestDbCleanTaskAlwaysRegisteredAndParsed(t *testing.T) {
	day := 24 * time.Hour
	cases := []struct {
		name            string
		soft            string
		syncLog         string
		history         *int
		wantRetention   time.Duration
		wantSyncLog     time.Duration
		wantHistoryKeep int
	}{
		{"defaults", "90d", "30d", dbCleanIntPtr(100), 90 * day, 30 * day, 100},
		{"soft empty skips tombstone cleanup", "", "30d", dbCleanIntPtr(100), 0, 30 * day, 100},
		{"soft zero skips tombstone cleanup", "0", "30d", dbCleanIntPtr(100), 0, 30 * day, 100},
		{"soft invalid skips tombstone cleanup", "bad", "30d", dbCleanIntPtr(100), 0, 30 * day, 100},
		{"sync log empty skips cleanup", "90d", "", dbCleanIntPtr(100), 90 * day, 0, 100},
		{"sync log zero skips cleanup", "90d", "0", dbCleanIntPtr(100), 90 * day, 0, 100},
		{"sync log invalid skips cleanup", "90d", "bad", dbCleanIntPtr(100), 90 * day, 0, 100},
		{"history nil defaults to 100", "90d", "30d", nil, 90 * day, 30 * day, 100},
		{"history zero keeps unlimited", "90d", "30d", dbCleanIntPtr(0), 90 * day, 30 * day, 0},
		{"history custom", "90d", "30d", dbCleanIntPtr(20), 90 * day, 30 * day, 20},
		{"history negative falls back to 100", "90d", "30d", dbCleanIntPtr(-5), 90 * day, 30 * day, 100},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			calls := &dbCleanCalls{}
			a := newDbCleanTestApp(t, config.AppSettings{
				SoftDeleteRetentionTime: tc.soft,
				SyncLogRetentionTime:    tc.syncLog,
				HistoryKeepVersions:     tc.history,
			}, calls)

			task := registeredDbCleanTask(t, a)
			require.NotNil(t, task, "DbCleanup must always be registered")
			require.Equal(t, "DbCleanup", task.Name())
			require.Equal(t, 12*time.Hour, task.LoopInterval())
			require.True(t, task.IsStartupRun())

			dbTask, ok := task.(*DbCleanTask)
			require.True(t, ok)
			require.Equal(t, tc.wantRetention, dbTask.retentionDuration)
			require.Equal(t, tc.wantSyncLog, dbTask.syncLogRetentionDuration)
			require.Equal(t, tc.wantHistoryKeep, dbTask.historyKeepVersions)
		})
	}
}

func TestDbCleanTaskKeepsIndependentTokenCleanRegistration(t *testing.T) {
	a := newDbCleanTestApp(t, config.AppSettings{}, &dbCleanCalls{})
	names := make([]string, 0)
	for _, factory := range GetFactoriesWithApp() {
		candidate, err := factory(a)
		require.NoError(t, err)
		if candidate != nil {
			names = append(names, candidate.Name())
		}
	}
	require.Contains(t, names, "DbCleanup")
	require.Contains(t, names, "TokenClean")
}

func TestDbCleanTaskRunInvocationMatrix(t *testing.T) {
	day := 24 * time.Hour
	cases := []struct {
		name                 string
		soft                 string
		syncLog              string
		history              *int
		wantTombstoneClean   bool
		wantHistoryClean     bool
		wantSyncLogClean     bool
		wantHistoryKeep      int
		wantRetention        time.Duration
		wantSyncLogRetention time.Duration
	}{
		{"defaults invoke all", "90d", "30d", dbCleanIntPtr(100), true, true, true, 100, 90 * day, 30 * day},
		{"soft zero skips tombstones but cleans sync logs", "0", "30d", dbCleanIntPtr(100), false, false, true, 0, 0, 30 * day},
		{"soft empty skips tombstones but cleans sync logs", "", "30d", dbCleanIntPtr(100), false, false, true, 0, 0, 30 * day},
		{"history zero skips history trim but keeps tombstones", "90d", "30d", dbCleanIntPtr(0), true, false, true, 0, 90 * day, 30 * day},
		{"sync log zero skips logs only", "90d", "0", dbCleanIntPtr(20), true, true, false, 20, 90 * day, 0},
		{"sync log empty skips logs only", "90d", "", dbCleanIntPtr(20), true, true, false, 20, 90 * day, 0},
		{"sync log invalid skips logs only", "90d", "bad", dbCleanIntPtr(20), true, true, false, 20, 90 * day, 0},
		{"history nil uses 100", "90d", "30d", nil, true, true, true, 100, 90 * day, 30 * day},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			calls := &dbCleanCalls{}
			a := newDbCleanTestApp(t, config.AppSettings{
				SoftDeleteRetentionTime: tc.soft,
				SyncLogRetentionTime:    tc.syncLog,
				HistoryKeepVersions:     tc.history,
			}, calls)

			task, err := NewDbCleanTask(a)
			require.NoError(t, err)
			require.NotNil(t, task)

			before := time.Now()
			require.NoError(t, task.Run(context.Background()))
			after := time.Now()

			if tc.wantTombstoneClean {
				require.Len(t, calls.noteCleanup, 1)
				require.Len(t, calls.fileCleanup, 1)
				require.Len(t, calls.settingCleanup, 1)
				requireDBLastCleanCutoff(t, calls.noteCleanup[0], before, after, tc.wantRetention)
				requireDBLastCleanCutoff(t, calls.fileCleanup[0], before, after, tc.wantRetention)
				requireDBLastCleanCutoff(t, calls.settingCleanup[0], before, after, tc.wantRetention)
			} else {
				require.Empty(t, calls.noteCleanup)
				require.Empty(t, calls.fileCleanup)
				require.Empty(t, calls.settingCleanup)
			}

			if tc.wantHistoryClean {
				require.Len(t, calls.historyCleanup, 1)
				requireDBLastCleanCutoff(t, calls.historyCleanup[0], before, after, tc.wantRetention)
				require.Equal(t, []int{tc.wantHistoryKeep}, calls.historyKeep)
			} else {
				require.Empty(t, calls.historyCleanup)
				require.Empty(t, calls.historyKeep)
			}

			if tc.wantSyncLogClean {
				require.Len(t, calls.syncLogCleanup, 1)
				requireDBLastCleanCutoff(t, calls.syncLogCleanup[0], before, after, tc.wantSyncLogRetention)
			} else {
				require.Empty(t, calls.syncLogCleanup)
			}

			// 去重与闲置连接回收与保留开关无关，始终执行。
			require.Equal(t, 1, calls.noteDuplicate)
			require.Equal(t, 1, calls.fileDuplicate)
		})
	}
}

func TestDbCleanTaskDefaultConfigPathSemantics(t *testing.T) {
	day := 24 * time.Hour

	cfg, path, err := app.LoadConfig("../../config/config.yaml")
	require.NoError(t, err)
	require.FileExists(t, path)
	require.Equal(t, "90d", cfg.App.SoftDeleteRetentionTime)
	require.Equal(t, "30d", cfg.App.SyncLogRetentionTime)
	require.NotNil(t, cfg.App.HistoryKeepVersions)
	require.Equal(t, 100, *cfg.App.HistoryKeepVersions)

	a := newDbCleanTestApp(t, cfg.App, &dbCleanCalls{})
	task, err := NewDbCleanTask(a)
	require.NoError(t, err)
	require.NotNil(t, task)
	dbTask, ok := task.(*DbCleanTask)
	require.True(t, ok)
	require.Equal(t, 90*day, dbTask.retentionDuration)
	require.Equal(t, 30*day, dbTask.syncLogRetentionDuration)
	require.Equal(t, 100, dbTask.historyKeepVersions)

	// 经 LoadConfig 的缺省配置同样对齐 90d/30d/100。
	minimalPath := filepath.Join(t.TempDir(), "config.yaml")
	require.NoError(t, os.WriteFile(minimalPath, []byte("app: {}\n"), 0644))
	minimalCfg, _, err := app.LoadConfig(minimalPath)
	require.NoError(t, err)
	require.Equal(t, "90d", minimalCfg.App.SoftDeleteRetentionTime)
	require.Equal(t, "30d", minimalCfg.App.SyncLogRetentionTime)
	require.NotNil(t, minimalCfg.App.HistoryKeepVersions)
	require.Equal(t, 100, *minimalCfg.App.HistoryKeepVersions)
}

func TestDbCleanExplicitOptOutFromYAML(t *testing.T) {
	file := filepath.Join(t.TempDir(), "config.yaml")
	require.NoError(t, os.WriteFile(file, []byte(`app:
  soft-delete-retention-time: ""
  sync-log-retention-time: ""
  history-keep-versions: 0
`), 0600))
	cfg, _, err := app.LoadConfig(file)
	require.NoError(t, err)
	require.Empty(t, cfg.App.SoftDeleteRetentionTime)
	require.Empty(t, cfg.App.SyncLogRetentionTime)
	require.NotNil(t, cfg.App.HistoryKeepVersions)
	require.Zero(t, *cfg.App.HistoryKeepVersions)
}
