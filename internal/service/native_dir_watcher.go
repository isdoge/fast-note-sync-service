package service

import (
	"context"
	"path/filepath"
	"strings"
	"time"

	"github.com/haierkeys/fast-note-sync-service/internal/domain"
	"github.com/radovskyb/watcher"
	"go.uber.org/zap"
)

// startWatcher watches a bidirectional mapping target. It only schedules
// reconciles: the filesystem event is a hint, never the source of truth. All
// decisions are re-derived from hashes at reconcile time.
// startWatcher 监听双向映射目标。它只负责调度对账：文件系统事件只是提示，绝不是
// 事实来源；所有判断在对账时按哈希重新推导。
func (s *nativeDirService) startWatcher(m *domain.NativeDirMapping, rt *nativeDirRuntime) error {
	if m.Mode != domain.NativeDirModeBidirectional {
		return nil
	}
	if _, err := filepath.Abs(m.Path); err != nil {
		return err
	}
	w := watcher.New()
	w.SetMaxEvents(4096)
	w.FilterOps(watcher.Create, watcher.Write, watcher.Remove, watcher.Rename, watcher.Move)
	if err := w.AddRecursive(m.Path); err != nil {
		return err
	}

	interval := s.cfg().Debounce()
	if interval <= 0 {
		interval = 2 * time.Second
	}
	watchInterval := interval
	if watchInterval > 5*time.Second {
		watchInterval = 5 * time.Second
	}

	rt.wg.Add(2)
	go func() {
		defer rt.wg.Done()
		if err := w.Start(watchInterval); err != nil {
			s.logger.Warn("native directory: watcher stopped", zap.Uint64("mappingId", m.ID), zap.Error(err))
		}
	}()
	go func() {
		defer rt.wg.Done()
		for {
			select {
			case <-rt.stopCh:
				w.Close()
				return
			case event, ok := <-w.Event:
				if !ok {
					return
				}
				s.onWatchEvent(m, rt, event)
			case err, ok := <-w.Error:
				if !ok {
					return
				}
				s.logger.Warn("native directory: watcher error", zap.Uint64("mappingId", m.ID), zap.Error(err))
			case <-w.Closed:
				return
			}
		}
	}()
	return nil
}

// onWatchEvent turns one raw event into at most one debounced reconcile.
// onWatchEvent 把一个原始事件折叠为至多一次防抖对调。
func (s *nativeDirService) onWatchEvent(m *domain.NativeDirMapping, rt *nativeDirRuntime, event watcher.Event) {
	rel, err := filepath.Rel(m.Path, event.Path)
	if err != nil {
		return
	}
	rel = filepath.ToSlash(rel)
	if rel == "." || strings.HasPrefix(rel, "../") {
		return
	}
	if rel == nativeDirInternalDir || strings.HasPrefix(rel, nativeDirInternalDir+"/") {
		return
	}
	if rel == ".git" || strings.HasPrefix(rel, ".git/") {
		return
	}
	if nativeDirExcluded(m.ExcludePatterns, rel) {
		return
	}
	if rel == ".obsidian" && !m.IncludeSettings {
		return
	}
	if rt.isSuppressed(rel) {
		return
	}
	delay := s.cfg().Debounce()
	if delay <= 0 {
		delay = 2 * time.Second
	}
	rt.debounceMu.Lock()
	if rt.debounceTimer != nil {
		rt.debounceTimer.Stop()
	}
	rt.debounceTimer = time.AfterFunc(delay, func() {
		select {
		case <-rt.stopCh:
			return
		default:
		}
		if rt.isStopped() {
			return
		}
		s.enqueueReconcile(context.Background(), m.ID)
	})
	rt.debounceMu.Unlock()
}
