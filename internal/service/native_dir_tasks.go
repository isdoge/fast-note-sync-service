package service

import (
	"context"
	"errors"
	"time"

	"github.com/haierkeys/fast-note-sync-service/internal/domain"
	"go.uber.org/zap"
	"gorm.io/gorm"
)

// enqueueReconcile persists a reconcile request, deduplicated against pending or
// running work for the same mapping. The dedupe is what keeps a burst of watcher
// events from spawning a burst of full scans.
// enqueueReconcile 持久化一次对账请求，并与同一映射已完成/运行中的任务去重。
// 去重避免一串监听事件派生出成批全量扫描。
func (s *nativeDirService) enqueueReconcile(ctx context.Context, mappingID uint64) {
	if mappingID == 0 {
		return
	}
	select {
	case <-s.stopCh:
		return
	default:
	}
	m, err := s.repo.GetMapping(ctx, mappingID)
	if err != nil {
		return
	}
	if !m.Enabled || !m.Initialized || m.Status == domain.NativeDirStatusPaused || !s.cfg().EnabledValue() {
		return
	}
	has, err := s.repo.HasPendingTask(ctx, mappingID, domain.NativeDirTaskKindReconcile)
	if err != nil {
		s.logger.Warn("native directory: check pending task failed", zap.Uint64("mappingId", mappingID), zap.Error(err))
		return
	}
	if has {
		return
	}
	task := &domain.NativeDirTask{
		MappingID: mappingID,
		Kind:      domain.NativeDirTaskKindReconcile,
		State:     domain.NativeDirTaskStatePending,
	}
	if err := s.repo.CreateTask(ctx, task); err != nil {
		s.logger.Warn("native directory: enqueue reconcile failed", zap.Uint64("mappingId", mappingID), zap.Error(err))
	}
}

// periodicLoop ensures the authoritative full reconcile still happens even if
// every filesystem event was missed.
// periodicLoop 保证即使漏掉全部文件系统事件，权威的全量对账仍会执行。
func (s *nativeDirService) periodicLoop(mappingID uint64, rt *nativeDirRuntime) {
	interval := s.cfg().ReconcileInterval()
	if interval <= 0 {
		interval = 10 * time.Minute
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-s.stopCh:
			return
		case <-rt.stopCh:
			return
		case <-ticker.C:
			s.enqueueReconcile(context.Background(), mappingID)
		}
	}
}

// workerLoop is the single consumer of the persistent task queue. Tasks survive
// restarts; a task that keeps failing is marked failed instead of spinning.
// workerLoop 是持久任务队列的唯一消费者。任务跨重启保留；持续失败的任务标记
// failed，不再无限重试。
func (s *nativeDirService) workerLoop() {
	defer close(s.workerDone)
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-s.stopCh:
			return
		case <-ticker.C:
			s.drainTasks()
		}
	}
}

func (s *nativeDirService) drainTasks() {
	for i := 0; i < 50; i++ {
		select {
		case <-s.stopCh:
			return
		default:
		}
		task, err := s.repo.ClaimPendingTask(context.Background())
		if err != nil {
			if !errors.Is(err, gorm.ErrRecordNotFound) {
				s.logger.Warn("native directory: claim task failed", zap.Error(err))
			}
			return
		}
		if task == nil {
			return
		}
		s.runTask(context.Background(), task)
	}
}

func (s *nativeDirService) runTask(ctx context.Context, task *domain.NativeDirTask) {
	m, err := s.repo.GetMapping(ctx, task.MappingID)
	if err != nil {
		s.finishTask(ctx, task, domain.NativeDirTaskStateFailed, "mapping not found")
		return
	}
	if !m.Enabled || !m.Initialized || m.Status == domain.NativeDirStatusPaused || !s.cfg().EnabledValue() {
		s.finishTask(ctx, task, domain.NativeDirTaskStateDone, "mapping disabled or paused")
		return
	}

	rt := s.getRuntime(m.ID)
	if rt == nil {
		if err := s.startRuntime(ctx, m); err != nil {
			var paused *errNativeDirGuardPaused
			if errors.As(err, &paused) {
				s.finishTask(ctx, task, domain.NativeDirTaskStateDone, paused.Reason)
				return
			}
			s.finishTask(ctx, task, domain.NativeDirTaskStateFailed, err.Error())
			return
		}
		rt = s.getRuntime(m.ID)
	}
	if rt == nil {
		s.finishTask(ctx, task, domain.NativeDirTaskStateDone, "mapping is not running")
		return
	}

	rt.reconcileMu.Lock()
	_, recErr := s.reconcileLocked(ctx, m, rt)
	rt.reconcileMu.Unlock()

	if recErr == nil {
		s.finishTask(ctx, task, domain.NativeDirTaskStateDone, "")
		return
	}
	var paused *errNativeDirGuardPaused
	if errors.As(recErr, &paused) {
		s.finishTask(ctx, task, domain.NativeDirTaskStateDone, paused.Reason)
		return
	}
	if task.Attempts >= 3 {
		s.finishTask(ctx, task, domain.NativeDirTaskStateFailed, recErr.Error())
		return
	}
	task.LastError = recErr.Error()
	task.State = domain.NativeDirTaskStatePending
	task.UpdatedAt = time.Now()
	if err := s.repo.UpdateTask(ctx, task); err != nil {
		s.logger.Warn("native directory: requeue task failed", zap.Uint64("taskId", task.ID), zap.Error(err))
	}
}

func (s *nativeDirService) finishTask(ctx context.Context, task *domain.NativeDirTask, state, lastErr string) {
	task.State = state
	task.LastError = lastErr
	task.UpdatedAt = time.Now()
	if err := s.repo.UpdateTask(ctx, task); err != nil {
		s.logger.Warn("native directory: finish task failed", zap.Uint64("taskId", task.ID), zap.Error(err))
	}
	if state == domain.NativeDirTaskStateDone {
		_ = s.repo.PurgeFinishedTasks(ctx, task.MappingID)
	}
}
