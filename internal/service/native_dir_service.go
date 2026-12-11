package service

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	appconfig "github.com/haierkeys/fast-note-sync-service/internal/config"
	"github.com/haierkeys/fast-note-sync-service/internal/domain"
	"github.com/haierkeys/fast-note-sync-service/internal/dto"
	"github.com/haierkeys/fast-note-sync-service/pkg/code"
	"go.uber.org/zap"
)

// NativeDirectoryBroadcaster is the late-bound WebSocket broadcaster. The
// native-directory service is constructed before the WebSocket server exists
// (the server is created in the router), so the app calls SetBroadcaster from
// App.SetWSS instead of injecting it at construction time.
// NativeDirectoryBroadcaster 是延迟绑定的 WebSocket 广播器。本地目录服务在
// WebSocket 服务器之前构造（后者在路由层创建），因此由 App.SetWSS 调用
// SetBroadcaster 注入，而不是构造时依赖。
type NativeDirectoryBroadcaster interface {
	BroadcastToUser(uid int64, c *code.Code, action string)
}

// NativeDirectoryConfigProvider returns the live native-directory config so the
// global switch and allowed roots take effect without a restart.
// NativeDirectoryConfigProvider 返回实时本地目录配置，让全局开关和允许根无需重启生效。
type NativeDirectoryConfigProvider func() appconfig.NativeDirectoryConfig

// NativeDirectoryGlobalSetter persists the global switch. It is supplied by the
// app container because writing config.yaml is an app concern.
// NativeDirectoryGlobalSetter 持久化全局开关，由 app 容器提供（写 config.yaml 属于 app 职责）。
type NativeDirectoryGlobalSetter func(enabled bool) error

// NativeDirectoryService manages the built-in native-directory feature.
// NativeDirectoryService 管理内置本地目录功能。
type NativeDirectoryService interface {
	Start(ctx context.Context) error
	Shutdown(ctx context.Context) error
	SetBroadcaster(b NativeDirectoryBroadcaster)
	SyncGlobalRuntime(ctx context.Context) error

	Overview(ctx context.Context) (*dto.NativeDirectoryOverview, error)
	DetectLegacyCandidates(ctx context.Context) ([]*dto.NativeDirectoryLegacyCandidate, bool, error)
	SetGlobalEnabled(ctx context.Context, enabled bool) (*dto.NativeDirectoryOverview, error)
	GetMapping(ctx context.Context, id uint64) (*dto.NativeDirectoryMappingView, error)
	CreateMapping(ctx context.Context, req *dto.NativeDirectoryMappingRequest) (*dto.NativeDirectoryMappingView, error)
	UpdateMapping(ctx context.Context, id uint64, req *dto.NativeDirectoryMappingRequest) (*dto.NativeDirectoryMappingView, error)
	DeleteMapping(ctx context.Context, id uint64) error
	Action(ctx context.Context, id uint64, action string) (*dto.NativeDirectoryActionResult, error)
	Conflicts(ctx context.Context, id uint64) ([]*dto.NativeDirectoryConflictView, error)
	ResolveConflict(ctx context.Context, id uint64, conflictID uint64, action string) (*dto.NativeDirectoryConflictView, error)
}

// Native directory actions accepted by Action.
// Action 接受的本地目录操作。
const (
	NativeDirectoryActionEnable  = "enable"
	NativeDirectoryActionDisable = "disable"
	NativeDirectoryActionScan    = "scan"
	NativeDirectoryActionAdopt   = "adopt"
	NativeDirectoryActionRescan  = "rescan"
	NativeDirectoryActionPause   = "pause"
	NativeDirectoryActionResume  = "resume"
)

// nativeDirRuntime holds the per-mapping goroutines and serialization locks.
// nativeDirRuntime 持有逐映射协程与串行化锁。
type nativeDirRuntime struct {
	id          uint64
	uid         int64
	vaultID     int64
	stopOnce    sync.Once
	stopCh      chan struct{}
	doneCh      chan struct{}
	reconciling atomic.Int32
	// wg tracks the runtime goroutines (periodic loop and watcher); one reaper
	// closes doneCh after they all return.
	// wg 跟踪运行时协程（周期循环与监听器）；一个回收协程在它们全部退出后关闭 doneCh。
	wg sync.WaitGroup

	debounceMu    sync.Mutex
	debounceTimer *time.Timer

	// reconcileMu serializes full reconciles and single-path write-backs for one
	// mapping, so an out-of-order watcher event can never run concurrently with a
	// periodic reconcile.
	// reconcileMu 串行化同一映射的全量对账与单路径写回，乱序监听事件不会与周期对账并发。
	reconcileMu sync.Mutex

	suppressMu sync.Mutex
	suppressed map[string]time.Time
}

func newNativeDirRuntime(id uint64, uid, vaultID int64) *nativeDirRuntime {
	return &nativeDirRuntime{
		id:         id,
		uid:        uid,
		vaultID:    vaultID,
		stopCh:     make(chan struct{}),
		doneCh:     make(chan struct{}),
		suppressed: make(map[string]time.Time),
	}
}

func (rt *nativeDirRuntime) stop() {
	rt.stopOnce.Do(func() {
		rt.debounceMu.Lock()
		if rt.debounceTimer != nil {
			rt.debounceTimer.Stop()
		}
		close(rt.stopCh)
		rt.debounceMu.Unlock()
	})
}

func (rt *nativeDirRuntime) scheduleDebounce(delay time.Duration, fn func()) {
	if delay <= 0 {
		delay = 2 * time.Second
	}
	rt.debounceMu.Lock()
	defer rt.debounceMu.Unlock()
	select {
	case <-rt.stopCh:
		return
	default:
	}
	if rt.debounceTimer != nil {
		rt.debounceTimer.Stop()
	}
	rt.debounceTimer = time.AfterFunc(delay, func() {
		select {
		case <-rt.stopCh:
			return
		default:
		}
		fn()
	})
}

func (rt *nativeDirRuntime) isStopped() bool {
	select {
	case <-rt.stopCh:
		return true
	default:
		return false
	}
}

func (rt *nativeDirRuntime) suppress(rel string, d time.Duration) {
	rt.suppressMu.Lock()
	rt.suppressed[rel] = time.Now().Add(d)
	rt.suppressMu.Unlock()
}

// isSuppressed reports whether a watcher event for rel should be ignored because
// this service just wrote that path itself. It never suppresses the authoritative
// periodic reconcile: suppression only drops redundant event-triggered work.
// isSuppressed 判断某路径的监听事件是否应忽略（服务刚自己写过）。它只丢弃多余的
// 事件触发工作，不影响权威的周期全量对账。
func (rt *nativeDirRuntime) isSuppressed(rel string) bool {
	rt.suppressMu.Lock()
	defer rt.suppressMu.Unlock()
	exp, ok := rt.suppressed[rel]
	if !ok {
		return false
	}
	if time.Now().After(exp) {
		delete(rt.suppressed, rel)
		return false
	}
	return true
}

type nativeDirService struct {
	repo       domain.NativeDirRepository
	vaultSvc   VaultService
	noteSvc    NoteService
	fileSvc    FileService
	folderSvc  FolderService
	settingSvc SettingService
	logger     *zap.Logger

	cfg       NativeDirectoryConfigProvider
	setGlobal NativeDirectoryGlobalSetter
	tempPath  string

	mu       sync.Mutex
	runtimes map[uint64]*nativeDirRuntime

	startMu       sync.Mutex
	started       bool
	workerOnce    sync.Once
	workerStarted bool
	stopCh        chan struct{}
	workerDone    chan struct{}

	broadcastMu sync.RWMutex
	broadcaster NativeDirectoryBroadcaster
}

type vaultMutationHookable interface {
	setVaultMutationHook(fn func(uid, vaultID int64))
}

// NewNativeDirectoryService creates the native-directory service.
// NewNativeDirectoryService 创建本地目录服务。
func NewNativeDirectoryService(
	repo domain.NativeDirRepository,
	vaultSvc VaultService,
	noteSvc NoteService,
	fileSvc FileService,
	folderSvc FolderService,
	settingSvc SettingService,
	logger *zap.Logger,
	cfg NativeDirectoryConfigProvider,
	setGlobal NativeDirectoryGlobalSetter,
	tempPath string,
) NativeDirectoryService {
	svc := &nativeDirService{
		repo:       repo,
		vaultSvc:   vaultSvc,
		noteSvc:    noteSvc,
		fileSvc:    fileSvc,
		folderSvc:  folderSvc,
		settingSvc: settingSvc,
		logger:     logger,
		cfg:        cfg,
		setGlobal:  setGlobal,
		tempPath:   tempPath,
		runtimes:   make(map[uint64]*nativeDirRuntime),
		stopCh:     make(chan struct{}),
		workerDone: make(chan struct{}),
	}
	if noteSvc != nil {
		if h, ok := any(noteSvc).(vaultMutationHookable); ok {
			h.setVaultMutationHook(svc.NotifyVaultUpdated)
		}
		if c := noteSvc.WithClient("native-directory", "native-directory", ""); c != nil {
			if h, ok := any(c).(vaultMutationHookable); ok {
				h.setVaultMutationHook(nil)
			}
			svc.noteSvc = c
		}
	}
	if fileSvc != nil {
		if h, ok := any(fileSvc).(vaultMutationHookable); ok {
			h.setVaultMutationHook(svc.NotifyVaultUpdated)
		}
		if c := fileSvc.WithClient("native-directory", "native-directory", ""); c != nil {
			if h, ok := any(c).(vaultMutationHookable); ok {
				h.setVaultMutationHook(nil)
			}
			svc.fileSvc = c
		}
	}
	if folderSvc != nil {
		if h, ok := any(folderSvc).(vaultMutationHookable); ok {
			h.setVaultMutationHook(svc.NotifyVaultUpdated)
		}
		if c := folderSvc.WithClient("native-directory", "native-directory", ""); c != nil {
			if h, ok := any(c).(vaultMutationHookable); ok {
				h.setVaultMutationHook(nil)
			}
			svc.folderSvc = c
		}
	}
	if settingSvc != nil {
		if h, ok := any(settingSvc).(vaultMutationHookable); ok {
			h.setVaultMutationHook(svc.NotifyVaultUpdated)
		}
		if c := settingSvc.WithClient("native-directory", "native-directory", ""); c != nil {
			if h, ok := any(c).(vaultMutationHookable); ok {
				h.setVaultMutationHook(nil)
			}
			svc.settingSvc = c
		}
	}
	return svc
}

// NotifyVaultUpdated schedules debounced reconciliation for active mappings bound
// to the given user vault after a remote or API/WS mutation.
// NotifyVaultUpdated 在远端或 API/WS 写入发生后，为对应用户与库上的活跃映射安排防抖对账。
func (s *nativeDirService) NotifyVaultUpdated(uid, vaultID int64) {
	if uid <= 0 || vaultID <= 0 || !s.cfg().EnabledValue() {
		return
	}
	s.startMu.Lock()
	started := s.started
	s.startMu.Unlock()
	if !started {
		return
	}
	s.mu.Lock()
	var matched []*nativeDirRuntime
	for _, rt := range s.runtimes {
		if rt.uid == uid && rt.vaultID == vaultID && !rt.isStopped() {
			matched = append(matched, rt)
		}
	}
	s.mu.Unlock()
	delay := s.cfg().Debounce()
	for _, rt := range matched {
		rtRef := rt
		rtRef.scheduleDebounce(delay, func() {
			s.enqueueReconcile(context.Background(), rtRef.id)
		})
	}
}

// SetBroadcaster wires the WebSocket broadcaster after the server is created.
// SetBroadcaster 在 WebSocket 服务器创建后注入广播器。
func (s *nativeDirService) SetBroadcaster(b NativeDirectoryBroadcaster) {
	s.broadcastMu.Lock()
	s.broadcaster = b
	s.broadcastMu.Unlock()
}

func (s *nativeDirService) broadcast(uid int64, c *code.Code, action string) {
	s.broadcastMu.RLock()
	b := s.broadcaster
	s.broadcastMu.RUnlock()
	if b != nil && uid > 0 {
		b.BroadcastToUser(uid, c, action)
	}
}

// Start recovers persisted tasks and starts enabled mappings. It is safe to call
// more than once.
// Start 恢复持久任务并启动已启用的映射；可重复调用。
func (s *nativeDirService) Start(ctx context.Context) error {
	s.startMu.Lock()
	if s.started {
		s.startMu.Unlock()
		return nil
	}
	s.started = true
	s.startMu.Unlock()

	if err := s.repo.ResetRunningTasks(ctx); err != nil {
		s.logger.Warn("native directory: reset running tasks failed", zap.Error(err))
	}

	cfg := s.cfg()
	if err := s.applyGlobalConfigState(ctx, cfg.EnabledValue()); err != nil {
		return err
	}
	if cfg.EnabledValue() {
		s.startWorker()
	}
	s.logger.Info("native directory service started", zap.Bool("enabled", cfg.EnabledValue()))
	return nil
}

// SyncGlobalRuntime aligns live mapping runtimes with the current config.yaml
// global switch after an in-place hot reload.
// SyncGlobalRuntime 在 config.yaml 热更新后，使运行中的映射与全局开关保持一致。
func (s *nativeDirService) SyncGlobalRuntime(ctx context.Context) error {
	s.startMu.Lock()
	started := s.started
	s.startMu.Unlock()
	if !started {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return s.applyGlobalConfigState(ctx, s.cfg().EnabledValue())
}

func (s *nativeDirService) applyGlobalConfigState(ctx context.Context, enabled bool) error {
	mappings, err := s.repo.ListMappings(ctx)
	if err != nil {
		return err
	}
	for _, m := range mappings {
		if !enabled {
			s.stopRuntime(m.ID)
			if m.Status != domain.NativeDirStatusPaused {
				s.setStatus(ctx, m, domain.NativeDirStatusDisabled, "")
			}
			s.purgePendingTasks(ctx, m.ID)
			continue
		}
		if !m.Enabled {
			if m.Status != domain.NativeDirStatusPaused {
				s.setStatus(ctx, m, domain.NativeDirStatusDisabled, "")
			}
			continue
		}
		if m.Status == domain.NativeDirStatusPaused {
			s.setStatus(ctx, m, domain.NativeDirStatusPaused, m.LastError)
			continue
		}
		if !m.Initialized {
			s.setStatus(ctx, m, domain.NativeDirStatusIdle, "awaiting adoption: run action=adopt to establish the baseline")
			continue
		}
		s.startWorker()
		if err := s.startRuntime(ctx, m); err != nil {
			var paused *errNativeDirGuardPaused
			if !errors.As(err, &paused) {
				s.setStatus(ctx, m, domain.NativeDirStatusError, err.Error())
			}
			continue
		}
		s.enqueueReconcile(ctx, m.ID)
	}
	return nil
}

// Shutdown stops watchers and the task worker. Running tasks are reset to
// pending so the next start re-reads the real state before acting.
// Shutdown 停止监听器与任务 worker；运行中的任务重置为 pending，下次启动时先读取
// 真实状态再执行。
func (s *nativeDirService) Shutdown(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	s.startMu.Lock()
	if !s.started {
		s.startMu.Unlock()
		return nil
	}
	s.started = false
	close(s.stopCh)
	s.startMu.Unlock()

	s.mu.Lock()
	runtimes := make([]*nativeDirRuntime, 0, len(s.runtimes))
	for id, rt := range s.runtimes {
		rt.stop()
		runtimes = append(runtimes, rt)
		delete(s.runtimes, id)
	}
	s.mu.Unlock()

	for _, rt := range runtimes {
		if err := waitNativeDirDone(ctx, rt.doneCh, 5*time.Second); err != nil {
			s.logger.Warn("native directory: runtime stop interrupted",
				zap.Uint64("mappingId", rt.id), zap.Error(err))
		}
	}
	s.startMu.Lock()
	workerStarted := s.workerStarted
	s.startMu.Unlock()
	if workerStarted {
		if err := waitNativeDirDone(ctx, s.workerDone, 5*time.Second); err != nil {
			s.logger.Warn("native directory: worker stop interrupted", zap.Error(err))
		}
	}

	if err := s.repo.ResetRunningTasks(context.Background()); err != nil {
		s.logger.Warn("native directory: reset running tasks on shutdown failed", zap.Error(err))
	}
	s.logger.Info("native directory service stopped")
	return nil
}

// waitNativeDirDone waits for a goroutine to finish, bounded by both the caller's
// context and a local timeout. A canceled context must not be ignored during a
// graceful shutdown.
// waitNativeDirDone 等待协程结束，同时受调用方 context 与本地超时约束；优雅关闭
// 时不能忽略已取消的 context。
func waitNativeDirDone(ctx context.Context, done <-chan struct{}, timeout time.Duration) error {
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return fmt.Errorf("timed out after %s", timeout)
	}
}

// ---------------- admin views ----------------

func (s *nativeDirService) toView(ctx context.Context, m *domain.NativeDirMapping) *dto.NativeDirectoryMappingView {
	pending, _ := s.repo.CountPendingTasks(ctx, m.ID)
	failed, _ := s.repo.CountFailedTasks(ctx, m.ID)
	conflicts, _ := s.repo.CountPendingConflicts(ctx, m.ID)
	synced, syncedErr := s.repo.CountSyncedItemsByKind(ctx, m.ID)
	// Counters are only meaningful when the query completed successfully. On
	// failure return zeroed placeholders plus syncedCountsAvailable=false so
	// clients can hide the numbers instead of showing a partial baseline.
	// 仅当查询成功且返回非空计数时才视为可用；失败时空计数并置
	// syncedCountsAvailable=false，客户端据此隐藏计数。
	syncedAvailable := syncedErr == nil && synced != nil
	if !syncedAvailable {
		synced = &domain.NativeDirSyncedCounts{}
	}
	return &dto.NativeDirectoryMappingView{
		ID:                    m.ID,
		Name:                  m.Name,
		UID:                   m.UID,
		VaultID:               m.VaultID,
		VaultName:             m.VaultName,
		Root:                  m.RootPath,
		RelativePath:          m.RelativePath,
		Path:                  m.Path,
		Mode:                  m.Mode,
		IncludeNotes:          m.IncludeNotes,
		IncludeFiles:          m.IncludeFiles,
		IncludeFolders:        m.IncludeFolders,
		IncludeSettings:       m.IncludeSettings,
		ExcludePatterns:       append([]string{}, m.ExcludePatterns...),
		Enabled:               m.Enabled,
		Initialized:           m.Initialized,
		Status:                m.Status,
		LastScanAt:            m.LastScanAt,
		LastSyncAt:            m.LastSyncAt,
		SyncedCountsAvailable: syncedAvailable,
		SyncedFileCount:       synced.Notes + synced.Files + synced.Settings,
		SyncedNoteCount:       synced.Notes,
		SyncedAttachmentCount: synced.Files,
		SyncedFolderCount:     synced.Folders,
		SyncedSettingCount:    synced.Settings,
		PendingCount:          pending,
		FailedCount:           failed,
		ConflictCount:         conflicts,
		LastError:             m.LastError,
	}
}

func (s *nativeDirService) Overview(ctx context.Context) (*dto.NativeDirectoryOverview, error) {
	mappings, err := s.repo.ListMappings(ctx)
	if err != nil {
		return nil, code.ErrorDBQuery.WithDetails(err.Error())
	}
	out := &dto.NativeDirectoryOverview{
		Enabled:      s.cfg().EnabledValue(),
		AllowedRoots: append([]string{}, s.cfg().AllowedRoots...),
		Mappings:     make([]*dto.NativeDirectoryMappingView, 0, len(mappings)),
	}
	for _, m := range mappings {
		out.Mappings = append(out.Mappings, s.toView(ctx, m))
	}
	return out, nil
}

func (s *nativeDirService) SetGlobalEnabled(ctx context.Context, enabled bool) (*dto.NativeDirectoryOverview, error) {
	if s.setGlobal == nil {
		return nil, code.ErrorServerInternal.WithDetails("native directory global setter is not configured")
	}
	if err := s.setGlobal(enabled); err != nil {
		return nil, code.ErrorConfigSaveFailed.WithDetails(err.Error())
	}
	if err := s.applyGlobalConfigState(ctx, enabled); err != nil {
		return nil, code.ErrorDBQuery.WithDetails(err.Error())
	}
	return s.Overview(ctx)
}

func (s *nativeDirService) GetMapping(ctx context.Context, id uint64) (*dto.NativeDirectoryMappingView, error) {
	m, err := s.loadMapping(ctx, id)
	if err != nil {
		return nil, err
	}
	return s.toView(ctx, m), nil
}

// ---------------- mapping CRUD ----------------

func (s *nativeDirService) CreateMapping(ctx context.Context, req *dto.NativeDirectoryMappingRequest) (*dto.NativeDirectoryMappingView, error) {
	m, err := s.buildMapping(ctx, req, nil)
	if err != nil {
		return nil, err
	}
	if err := s.repo.CreateMapping(ctx, m); err != nil {
		return nil, code.ErrorDBQuery.WithDetails(err.Error())
	}
	if m.Enabled && s.cfg().EnabledValue() {
		if !m.Initialized {
			s.setStatus(ctx, m, domain.NativeDirStatusIdle, "awaiting adoption: run action=adopt to establish the baseline")
		} else if err := s.startRuntime(ctx, m); err != nil {
			s.setStatus(ctx, m, domain.NativeDirStatusError, err.Error())
		} else {
			s.enqueueReconcile(ctx, m.ID)
		}
	}
	return s.toView(ctx, m), nil
}

func (s *nativeDirService) UpdateMapping(ctx context.Context, id uint64, req *dto.NativeDirectoryMappingRequest) (*dto.NativeDirectoryMappingView, error) {
	existing, err := s.loadMapping(ctx, id)
	if err != nil {
		return nil, err
	}
	updated, err := s.buildMapping(ctx, req, existing)
	if err != nil {
		return nil, err
	}
	updated.ID = existing.ID
	updated.CreatedAt = existing.CreatedAt

	targetChanged := updated.Path != existing.Path || updated.UID != existing.UID || updated.VaultID != existing.VaultID
	if targetChanged {
		if existing.Initialized {
			return nil, code.ErrorNativeDirMappingInUse.WithDetails(
				fmt.Sprintf("mapping %d is already initialized; delete and recreate it to change uid, vault or directory path", existing.ID))
		}
		items, _ := s.repo.ListItems(ctx, existing.ID)
		if len(items) > 0 {
			return nil, code.ErrorNativeDirMappingInUse.WithDetails(
				fmt.Sprintf("mapping %d has %d baseline items; delete and recreate it to change its target", existing.ID, len(items)))
		}
		s.stopRuntime(existing.ID)
		s.purgePendingTasks(ctx, existing.ID)
		updated.Initialized = false
	}

	if err := s.repo.UpdateMapping(ctx, updated); err != nil {
		return nil, code.ErrorDBQuery.WithDetails(err.Error())
	}
	s.stopRuntime(existing.ID)
	if updated.Enabled {
		if !s.cfg().EnabledValue() {
			if updated.Status != domain.NativeDirStatusPaused {
				s.setStatus(ctx, updated, domain.NativeDirStatusDisabled, "")
			}
		} else if updated.Status != domain.NativeDirStatusPaused {
			if !updated.Initialized {
				s.setStatus(ctx, updated, domain.NativeDirStatusIdle, "awaiting adoption: run action=adopt to establish the baseline")
			} else if err := s.startRuntime(ctx, updated); err != nil {
				var paused *errNativeDirGuardPaused
				if !errors.As(err, &paused) {
					s.setStatus(ctx, updated, domain.NativeDirStatusError, err.Error())
				}
			} else {
				s.enqueueReconcile(ctx, updated.ID)
			}
		}
	} else {
		if updated.Status != domain.NativeDirStatusPaused {
			s.setStatus(ctx, updated, domain.NativeDirStatusDisabled, "")
		}
	}
	return s.toView(ctx, updated), nil
}

func (s *nativeDirService) DeleteMapping(ctx context.Context, id uint64) error {
	m, err := s.loadMapping(ctx, id)
	if err != nil {
		return err
	}
	s.stopRuntime(m.ID)
	s.purgePendingTasks(ctx, m.ID)
	if err := s.repo.DeleteItems(ctx, m.ID); err != nil {
		return code.ErrorDBQuery.WithDetails(err.Error())
	}
	if err := s.repo.DeleteConflicts(ctx, m.ID); err != nil {
		return code.ErrorDBQuery.WithDetails(err.Error())
	}
	if err := s.repo.DeleteMapping(ctx, m.ID); err != nil {
		return code.ErrorDBQuery.WithDetails(err.Error())
	}
	// Ordinary files in the directory are deliberately left untouched.
	// 目录中的普通文件刻意保留，不做任何物理删除。
	return nil
}

func (s *nativeDirService) Action(ctx context.Context, id uint64, action string) (*dto.NativeDirectoryActionResult, error) {
	m, err := s.loadMapping(ctx, id)
	if err != nil {
		return nil, err
	}
	result := &dto.NativeDirectoryActionResult{Action: action}
	switch strings.ToLower(strings.TrimSpace(action)) {
	case NativeDirectoryActionScan:
		if err := s.ensurePathAllowed(m); err != nil {
			return nil, err
		}
		preview, err := s.previewScan(ctx, m)
		if err != nil {
			return nil, err
		}
		m.LastScanAt = time.Now().UnixMilli()
		if m.Status != domain.NativeDirStatusPaused {
			m.LastError = ""
			if m.Enabled && s.cfg().EnabledValue() {
				m.Status = domain.NativeDirStatusIdle
			} else {
				m.Status = domain.NativeDirStatusDisabled
			}
		}
		_ = s.repo.UpdateMapping(ctx, m)
		result.Preview = preview
	case NativeDirectoryActionAdopt:
		if err := s.ensurePathAllowed(m); err != nil {
			return nil, err
		}
		preview, err := s.adopt(ctx, m)
		if err != nil {
			return nil, err
		}
		m.LastScanAt = time.Now().UnixMilli()
		if m.Status != domain.NativeDirStatusPaused {
			m.LastError = ""
			if m.Enabled && s.cfg().EnabledValue() {
				m.Status = domain.NativeDirStatusIdle
			} else {
				m.Status = domain.NativeDirStatusDisabled
			}
		}
		_ = s.repo.UpdateMapping(ctx, m)
		result.Preview = preview
	case NativeDirectoryActionEnable:
		if !s.cfg().EnabledValue() {
			return nil, code.ErrorNativeDirDisabled
		}
		if !m.Initialized {
			return nil, code.ErrorNativeDirActionInvalid.WithDetails("mapping has no adopted baseline; run action=adopt first")
		}
		if err := s.ensurePathAllowed(m); err != nil {
			return nil, err
		}
		m.Enabled = true
		m.Status = domain.NativeDirStatusIdle
		m.LastError = ""
		if err := s.repo.UpdateMapping(ctx, m); err != nil {
			return nil, code.ErrorDBQuery.WithDetails(err.Error())
		}
		if err := s.startRuntime(ctx, m); err != nil {
			var paused *errNativeDirGuardPaused
			if errors.As(err, &paused) {
				return nil, code.ErrorNativeDirPathNotAllowed.WithDetails(paused.Reason)
			}
			s.setStatus(ctx, m, domain.NativeDirStatusError, err.Error())
			return nil, code.ErrorServerInternal.WithDetails(err.Error())
		}
		s.enqueueReconcile(ctx, m.ID)
	case NativeDirectoryActionDisable:
		m.Enabled = false
		m.Status = domain.NativeDirStatusDisabled
		if err := s.repo.UpdateMapping(ctx, m); err != nil {
			return nil, code.ErrorDBQuery.WithDetails(err.Error())
		}
		s.stopRuntime(m.ID)
		s.purgePendingTasks(ctx, m.ID)
	case NativeDirectoryActionRescan:
		if !m.Enabled || !s.cfg().EnabledValue() {
			return nil, code.ErrorNativeDirDisabled
		}
		if !m.Initialized {
			return nil, code.ErrorNativeDirActionInvalid.WithDetails("mapping has no adopted baseline; run action=adopt first")
		}
		if m.Status == domain.NativeDirStatusPaused {
			return nil, code.ErrorNativeDirActionInvalid.WithDetails("mapping is paused; resume it before rescanning")
		}
		if err := s.verifyMountAndMarker(ctx, m, s.getRuntime(m.ID)); err != nil {
			var paused *errNativeDirGuardPaused
			if errors.As(err, &paused) {
				return nil, code.ErrorNativeDirPathNotAllowed.WithDetails(paused.Reason)
			}
			return nil, code.ErrorServerInternal.WithDetails(err.Error())
		}
		if err := s.startRuntime(ctx, m); err != nil {
			var paused *errNativeDirGuardPaused
			if errors.As(err, &paused) {
				return nil, code.ErrorNativeDirPathNotAllowed.WithDetails(paused.Reason)
			}
			return nil, code.ErrorServerInternal.WithDetails(err.Error())
		}
		s.enqueueReconcile(ctx, m.ID)
	case NativeDirectoryActionPause:
		m.Status = domain.NativeDirStatusPaused
		if m.LastError == "" {
			m.LastError = "paused by administrator"
		}
		if err := s.repo.UpdateMapping(ctx, m); err != nil {
			return nil, code.ErrorDBQuery.WithDetails(err.Error())
		}
		s.stopRuntime(m.ID)
	case NativeDirectoryActionResume:
		if !s.cfg().EnabledValue() {
			return nil, code.ErrorNativeDirDisabled
		}
		if !m.Enabled {
			return nil, code.ErrorNativeDirDisabled.WithDetails("mapping is disabled; enable it first")
		}
		if !m.Initialized {
			return nil, code.ErrorNativeDirActionInvalid.WithDetails("mapping has no adopted baseline; run action=adopt first")
		}
		if err := s.ensurePathAllowed(m); err != nil {
			return nil, err
		}
		m.Status = domain.NativeDirStatusIdle
		m.LastError = ""
		if err := s.repo.UpdateMapping(ctx, m); err != nil {
			return nil, code.ErrorDBQuery.WithDetails(err.Error())
		}
		if err := s.startRuntime(ctx, m); err != nil {
			var paused *errNativeDirGuardPaused
			if errors.As(err, &paused) {
				return nil, code.ErrorNativeDirPathNotAllowed.WithDetails(paused.Reason)
			}
			return nil, code.ErrorServerInternal.WithDetails(err.Error())
		}
		s.enqueueReconcile(ctx, m.ID)
	default:
		return nil, code.ErrorNativeDirActionInvalid.WithDetails(action)
	}
	view, err := s.GetMapping(ctx, m.ID)
	if err != nil {
		return nil, err
	}
	result.Mapping = view
	return result, nil
}

// ---------------- conflicts ----------------

func (s *nativeDirService) Conflicts(ctx context.Context, id uint64) ([]*dto.NativeDirectoryConflictView, error) {
	if _, err := s.loadMapping(ctx, id); err != nil {
		return nil, err
	}
	rows, err := s.repo.ListConflicts(ctx, id, "")
	if err != nil {
		return nil, code.ErrorDBQuery.WithDetails(err.Error())
	}
	out := make([]*dto.NativeDirectoryConflictView, 0, len(rows))
	for _, c := range rows {
		out = append(out, conflictToView(c))
	}
	return out, nil
}

func (s *nativeDirService) ResolveConflict(ctx context.Context, id uint64, conflictID uint64, action string) (*dto.NativeDirectoryConflictView, error) {
	m, err := s.loadMapping(ctx, id)
	if err != nil {
		return nil, err
	}
	c, err := s.repo.GetConflict(ctx, conflictID)
	if err != nil {
		return nil, code.ErrorNativeDirConflictNotFound
	}
	if c.MappingID != m.ID {
		return nil, code.ErrorNativeDirConflictNotFound
	}
	if c.State == domain.NativeDirConflictStateResolved {
		return nil, code.ErrorNativeDirConflictNotFound.WithDetails("conflict is already resolved")
	}
	switch action {
	case domain.NativeDirConflictActionKeepServer,
		domain.NativeDirConflictActionKeepLocal,
		domain.NativeDirConflictActionKeepBoth,
		domain.NativeDirConflictActionSkip:
	default:
		return nil, code.ErrorNativeDirActionInvalid.WithDetails(action)
	}
	if m.Mode != domain.NativeDirModeBidirectional && action == domain.NativeDirConflictActionKeepLocal {
		return nil, code.ErrorNativeDirActionInvalid.WithDetails("keep_local requires a bidirectional mapping")
	}

	resolved, err := s.applyConflictResolution(ctx, m, c, action)
	if err != nil {
		return nil, err
	}
	return conflictToView(resolved), nil
}

func conflictToView(c *domain.NativeDirConflict) *dto.NativeDirectoryConflictView {
	if c == nil {
		return nil
	}
	return &dto.NativeDirectoryConflictView{
		ID:             c.ID,
		MappingID:      c.MappingID,
		Path:           c.Path,
		Kind:           c.Kind,
		Reason:         c.Reason,
		LocalHash:      c.LocalHash,
		ServerHash:     c.ServerHash,
		ServerRevision: c.ServerRevision,
		BaseHash:       c.BaseHash,
		LocalPath:      c.LocalPath,
		State:          c.State,
		Resolution:     c.Resolution,
		CreatedAt:      c.CreatedAt.UTC().Format(time.RFC3339),
	}
}

// ---------------- helpers ----------------

func (s *nativeDirService) loadMapping(ctx context.Context, id uint64) (*domain.NativeDirMapping, error) {
	m, err := s.repo.GetMapping(ctx, id)
	if err != nil {
		return nil, code.ErrorNativeDirNotFound
	}
	return m, nil
}

func (s *nativeDirService) setStatus(ctx context.Context, m *domain.NativeDirMapping, status, lastErr string) {
	if m == nil {
		return
	}
	m.Status = status
	m.LastError = lastErr
	if err := s.repo.UpdateMapping(ctx, m); err != nil {
		s.logger.Warn("native directory: persist status failed", zap.Uint64("mappingId", m.ID), zap.Error(err))
	}
}

func (s *nativeDirService) purgePendingTasks(ctx context.Context, mappingID uint64) {
	// Mark pending reconciles done by executing them? No: disabling must cancel
	// queued work. Purge finished rows and let the worker skip tasks whose mapping
	// is no longer enabled.
	// 禁用必须取消排队工作：清理已完成行，worker 执行时也会跳过已非启用的映射。
	_ = s.repo.CancelPendingTasks(ctx, mappingID)
	_ = s.repo.PurgeFinishedTasks(ctx, mappingID)
}

func (s *nativeDirService) ensurePathAllowed(m *domain.NativeDirMapping) error {
	roots, err := canonicalAllowedRoots(s.cfg().AllowedRoots)
	if err != nil {
		return err
	}
	if len(roots) == 0 {
		return code.ErrorNativeDirPathNotAllowed.WithDetails("native-directory.allowed-roots is empty")
	}
	if info, statErr := os.Lstat(m.Path); statErr == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			return code.ErrorNativeDirPathNotAllowed.WithDetails("mapping target is a symlink")
		}
		realPath, err := filepath.EvalSymlinks(m.Path)
		if err != nil {
			return code.ErrorNativeDirPathNotAllowed.WithDetails(err.Error())
		}
		for _, root := range roots {
			if pathWithin(root, realPath) {
				return nil
			}
		}
		return code.ErrorNativeDirPathNotAllowed.WithDetails(m.Path)
	} else if !m.Initialized && os.IsNotExist(statErr) {
		_, _, _, err := s.resolveMappingPath(&dto.NativeDirectoryMappingRequest{
			Root:         m.RootPath,
			RelativePath: m.RelativePath,
			Path:         m.Path,
		})
		return err
	} else {
		return code.ErrorNativeDirPathNotAllowed.WithDetails(statErr.Error())
	}
}

// buildMapping validates a request and returns the mapping to persist.
// buildMapping 校验请求并返回待持久化的映射。
func (s *nativeDirService) buildMapping(ctx context.Context, req *dto.NativeDirectoryMappingRequest, existing *domain.NativeDirMapping) (*domain.NativeDirMapping, error) {
	if req == nil {
		return nil, code.ErrorInvalidParams
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		return nil, code.ErrorInvalidParams.WithDetails("name is required")
	}
	if req.UID <= 0 || req.VaultID <= 0 {
		return nil, code.ErrorInvalidParams.WithDetails("uid and vaultId are required")
	}
	mode := strings.ToLower(strings.TrimSpace(req.Mode))
	if mode != domain.NativeDirModeReadonly && mode != domain.NativeDirModeBidirectional {
		return nil, code.ErrorInvalidParams.WithDetails("mode must be readonly or bidirectional")
	}

	vault, err := s.vaultSvc.Get(ctx, req.UID, req.VaultID)
	if err != nil {
		return nil, err
	}
	if vault == nil {
		return nil, code.ErrorVaultNotFound
	}

	root, rel, full, err := s.resolveMappingPath(req)
	if err != nil {
		return nil, err
	}
	if err := s.checkMappingOverlap(ctx, full, existing); err != nil {
		return nil, err
	}

	includeNotes := req.IncludeNotes == nil || *req.IncludeNotes
	includeFiles := req.IncludeFiles == nil || *req.IncludeFiles
	includeFolders := req.IncludeFolders == nil || *req.IncludeFolders
	includeSettings := req.IncludeSettings != nil && *req.IncludeSettings
	enabled := req.Enabled != nil && *req.Enabled

	status := domain.NativeDirStatusDisabled
	if enabled && s.cfg().EnabledValue() {
		status = domain.NativeDirStatusIdle
	}

	m := &domain.NativeDirMapping{
		Name:            name,
		UID:             req.UID,
		VaultID:         req.VaultID,
		VaultName:       vault.Name,
		RootPath:        root,
		RelativePath:    filepath.ToSlash(rel),
		Path:            full,
		Mode:            mode,
		IncludeNotes:    includeNotes,
		IncludeFiles:    includeFiles,
		IncludeFolders:  includeFolders,
		IncludeSettings: includeSettings,
		ExcludePatterns: normalizeExcludePatterns(req.Exclude),
		Enabled:         enabled,
		Status:          status,
	}
	if existing != nil {
		m.Initialized = existing.Initialized
		// Preserve a paused state across metadata edits; it is an explicit admin choice.
		// 元数据编辑保留 paused 状态，这是管理员的明确选择。
		if existing.Status == domain.NativeDirStatusPaused && enabled {
			m.Status = domain.NativeDirStatusPaused
			m.LastError = existing.LastError
		}
		m.LastScanAt = existing.LastScanAt
		m.LastSyncAt = existing.LastSyncAt
	}
	return m, nil
}

// resolveMappingPath resolves and validates the mapping target against the
// configured allowed roots. It accepts root+relativePath or a full path that is
// already inside an allowed root, canonicalizes symlinks and rejects escapes.
// resolveMappingPath 依据配置的允许根解析并校验映射目标。支持 root+relativePath
// 或已位于允许根内的完整 path；解析符号链接并拒绝越界。
func (s *nativeDirService) resolveMappingPath(req *dto.NativeDirectoryMappingRequest) (root, rel, full string, err error) {
	roots, err := canonicalAllowedRoots(s.cfg().AllowedRoots)
	if err != nil {
		return "", "", "", err
	}
	if len(roots) == 0 {
		return "", "", "", code.ErrorNativeDirPathNotAllowed.WithDetails("native-directory.allowed-roots is empty; configure it in config.yaml first")
	}

	var lexicalRoot string
	switch {
	case strings.TrimSpace(req.Root) != "":
		absRoot, absErr := filepath.Abs(filepath.Clean(req.Root))
		if absErr != nil {
			return "", "", "", code.ErrorNativeDirPathNotAllowed.WithDetails(absErr.Error())
		}
		canonical, ok := matchAllowedRoot(absRoot, roots)
		if !ok {
			return "", "", "", code.ErrorNativeDirPathNotAllowed.WithDetails(req.Root)
		}
		lexicalRoot = canonical
		rel = filepath.Clean(req.RelativePath)
		if rel == "." {
			rel = ""
		}
	case strings.TrimSpace(req.Path) != "":
		absPath, absErr := filepath.Abs(filepath.Clean(req.Path))
		if absErr != nil {
			return "", "", "", code.ErrorNativeDirPathNotAllowed.WithDetails(absErr.Error())
		}
		canonical, r, ok := matchAllowedRootContaining(absPath, roots)
		if !ok {
			return "", "", "", code.ErrorNativeDirPathNotAllowed.WithDetails(req.Path)
		}
		lexicalRoot = canonical
		rel = r
	default:
		return "", "", "", code.ErrorInvalidParams.WithDetails("root or path is required")
	}

	if strings.ContainsRune(rel, 0) {
		return "", "", "", code.ErrorNativeDirPathNotAllowed.WithDetails("path contains NUL")
	}
	rel = filepath.Clean(rel)
	if rel == "." {
		rel = ""
	}
	if filepath.IsAbs(rel) || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", "", "", code.ErrorNativeDirPathNotAllowed.WithDetails(rel)
	}

	full = filepath.Join(lexicalRoot, rel)
	if !pathWithin(lexicalRoot, full) {
		return "", "", "", code.ErrorNativeDirPathNotAllowed.WithDetails(full)
	}

	// The root must exist so symlink resolution is meaningful. The mapping target
	// itself may not exist yet; its parent chain is still checked.
	// 根必须存在才能解析符号链接；映射目标本身可以尚未创建，但父级链仍会校验。
	realRoot, evalErr := filepath.EvalSymlinks(lexicalRoot)
	if evalErr != nil {
		return "", "", "", code.ErrorNativeDirPathNotAllowed.WithDetails(evalErr.Error())
	}
	realFull := filepath.Join(realRoot, rel)
	if !pathWithin(realRoot, realFull) {
		return "", "", "", code.ErrorNativeDirPathNotAllowed.WithDetails(realFull)
	}
	if info, statErr := os.Lstat(realFull); statErr == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			return "", "", "", code.ErrorNativeDirPathNotAllowed.WithDetails("mapping target is a symlink")
		}
		realTarget, evalErr := filepath.EvalSymlinks(realFull)
		if evalErr != nil || !pathWithin(realRoot, realTarget) {
			return "", "", "", code.ErrorNativeDirPathNotAllowed.WithDetails("mapping target resolves outside the allowed root")
		}
		realFull = realTarget
	} else if !os.IsNotExist(statErr) {
		return "", "", "", code.ErrorNativeDirPathNotAllowed.WithDetails(statErr.Error())
	}
	if realFull != realRoot {
		if parent := filepath.Dir(realFull); parent != realRoot {
			if err := ensureSymlinkedParentInside(realRoot, parent); err != nil {
				return "", "", "", code.ErrorNativeDirPathNotAllowed.WithDetails(err.Error())
			}
		}
	}
	return realRoot, rel, realFull, nil
}

// checkMappingOverlap rejects nested or identical mapping targets. Two mappings
// sharing a directory would fight over the same files, so this is refused rather
// than silently serialized.
// checkMappingOverlap 拒绝相同或相互嵌套的映射目标。两个映射共用目录会互相争抢
// 同一批文件，因此直接拒绝而不是悄悄串行化。
func (s *nativeDirService) checkMappingOverlap(ctx context.Context, full string, existing *domain.NativeDirMapping) error {
	realFull := full
	if resolved, err := filepath.EvalSymlinks(full); err == nil {
		realFull = resolved
	}
	if err := s.checkInternalStorageOverlap(realFull); err != nil {
		return err
	}
	mappings, err := s.repo.ListMappings(ctx)
	if err != nil {
		return code.ErrorDBQuery.WithDetails(err.Error())
	}
	for _, other := range mappings {
		if existing != nil && other.ID == existing.ID {
			continue
		}
		otherPath := other.Path
		if resolved, err := filepath.EvalSymlinks(other.Path); err == nil {
			otherPath = resolved
		}
		if pathsOverlap(realFull, otherPath) {
			return code.ErrorNativeDirMappingConflict.WithDetails(
				fmt.Sprintf("%s overlaps mapping %d (%s)", realFull, other.ID, otherPath))
		}
	}
	return nil
}

func (s *nativeDirService) checkInternalStorageOverlap(realFull string) error {
	candidates := []string{
		"storage",
		filepath.Join("storage", "vault"),
		filepath.Join("storage", "temp"),
		s.setTempPath(s.tempPath),
	}
	for _, c := range candidates {
		if strings.TrimSpace(c) == "" {
			continue
		}
		abs, err := filepath.Abs(filepath.Clean(c))
		if err != nil {
			continue
		}
		if resolved, err := filepath.EvalSymlinks(abs); err == nil {
			abs = resolved
		}
		if pathsOverlap(realFull, abs) {
			return code.ErrorNativeDirPathNotAllowed.WithDetails(
				fmt.Sprintf("%s overlaps internal storage directory %s", realFull, abs))
		}
	}
	return nil
}

// startWorker launches the task worker exactly once.
// startWorker 只启动一次任务 worker。
func (s *nativeDirService) startWorker() {
	s.workerOnce.Do(func() {
		s.startMu.Lock()
		s.workerStarted = true
		s.startMu.Unlock()
		go s.workerLoop()
	})
}

func (s *nativeDirService) startRuntime(ctx context.Context, m *domain.NativeDirMapping) error {
	if !s.cfg().EnabledValue() || !m.Enabled || !m.Initialized {
		return nil
	}
	if m.Status == domain.NativeDirStatusPaused {
		return nil
	}
	s.startMu.Lock()
	started := s.started
	s.startMu.Unlock()
	if !started {
		return nil
	}
	s.startWorker()
	s.mu.Lock()
	if _, ok := s.runtimes[m.ID]; ok {
		s.mu.Unlock()
		return nil
	}
	rt := newNativeDirRuntime(m.ID, m.UID, m.VaultID)
	s.runtimes[m.ID] = rt
	s.mu.Unlock()

	if err := s.verifyMountAndMarker(ctx, m, rt); err != nil {
		return err
	}
	if m.Mode == domain.NativeDirModeBidirectional {
		if err := s.startWatcher(m, rt); err != nil {
			s.logger.Warn("native directory: watcher start failed; periodic reconcile still runs",
				zap.Uint64("mappingId", m.ID), zap.Error(err))
		}
	}
	rt.wg.Add(1)
	go func() {
		defer rt.wg.Done()
		s.periodicLoop(rt.id, rt)
	}()
	go func() {
		rt.wg.Wait()
		close(rt.doneCh)
	}()
	return nil
}

func (s *nativeDirService) stopRuntime(id uint64) {
	s.mu.Lock()
	rt, ok := s.runtimes[id]
	if ok {
		delete(s.runtimes, id)
	}
	s.mu.Unlock()
	if !ok {
		return
	}
	rt.stop()
	select {
	case <-rt.doneCh:
	case <-time.After(5 * time.Second):
		s.logger.Warn("native directory: runtime stop timed out", zap.Uint64("mappingId", id))
	}
}

func (s *nativeDirService) removeRuntime(id uint64) {
	s.mu.Lock()
	delete(s.runtimes, id)
	s.mu.Unlock()
}

func (s *nativeDirService) getRuntime(id uint64) *nativeDirRuntime {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.runtimes[id]
}

func (s *nativeDirService) setTempPath(p string) string {
	if p != "" {
		return p
	}
	return "storage/temp"
}

// canonicalAllowedRoots returns canonical absolute allowed roots. Roots that do
// not exist are skipped: a nonexistent root can never contain a mapping.
// canonicalAllowedRoots 返回规范化绝对允许根；不存在的根跳过（不可能包含映射）。
func canonicalAllowedRoots(roots []string) ([]string, error) {
	out := make([]string, 0, len(roots))
	seen := make(map[string]bool)
	for _, root := range roots {
		root = strings.TrimSpace(root)
		if root == "" {
			continue
		}
		abs, err := filepath.Abs(root)
		if err != nil {
			return nil, code.ErrorNativeDirPathNotAllowed.WithDetails(err.Error())
		}
		real, err := filepath.EvalSymlinks(abs)
		if err != nil {
			continue
		}
		if seen[real] {
			continue
		}
		seen[real] = true
		out = append(out, real)
	}
	return out, nil
}

func matchAllowedRoot(absRoot string, roots []string) (string, bool) {
	for _, root := range roots {
		if absRoot == root {
			return root, true
		}
	}
	// Also compare canonical forms when the requested root exists.
	if real, err := filepath.EvalSymlinks(absRoot); err == nil {
		for _, root := range roots {
			if real == root {
				return root, true
			}
		}
	}
	return "", false
}

func matchAllowedRootContaining(absPath string, roots []string) (string, string, bool) {
	for _, root := range roots {
		if pathWithin(root, absPath) {
			rel, err := filepath.Rel(root, absPath)
			if err == nil {
				if rel == "." {
					rel = ""
				}
				return root, rel, true
			}
		}
	}
	if real, err := filepath.EvalSymlinks(absPath); err == nil {
		for _, root := range roots {
			if pathWithin(root, real) {
				rel, err := filepath.Rel(root, real)
				if err == nil {
					if rel == "." {
						rel = ""
					}
					return root, rel, true
				}
			}
		}
	}
	return "", "", false
}

// pathWithin reports whether p is base or inside base.
// pathWithin 判断 p 是否等于 base 或位于 base 内。
func pathWithin(base, p string) bool {
	base = filepath.Clean(base)
	p = filepath.Clean(p)
	if p == base {
		return true
	}
	rel, err := filepath.Rel(base, p)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

func pathsOverlap(a, b string) bool {
	return pathWithin(a, b) || pathWithin(b, a)
}

func normalizeExcludePatterns(patterns []string) []string {
	out := make([]string, 0, len(patterns))
	for _, p := range patterns {
		p = strings.TrimSpace(filepath.ToSlash(p))
		if p == "" {
			continue
		}
		out = append(out, p)
	}
	return out
}
