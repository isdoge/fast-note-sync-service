package task

import (
	"context"
	"time"

	"github.com/haierkeys/fast-note-sync-service/internal/app"
	"github.com/haierkeys/fast-note-sync-service/pkg/util"
	"go.uber.org/zap"
)

// DbCleanTask 清理任务
type DbCleanTask struct {
	app                      *app.App
	logger                   *zap.Logger
	retentionDuration        time.Duration // <=0 表示不执行到期清理与历史版本保留清理
	syncLogRetentionDuration time.Duration // <=0 表示不清理同步日志
	historyKeepVersions      int           // 0 表示无限保留，不按到期时间删除历史
}

// Name 返回任务名称
func (t *DbCleanTask) Name() string {
	return "DbCleanup"
}

// LoopInterval 返回执行间隔
func (t *DbCleanTask) LoopInterval() time.Duration {
	return 12 * time.Hour
}

// IsStartupRun 是否立即执行一次
func (t *DbCleanTask) IsStartupRun() bool {
	return true
}

// Run 执行清理任务
func (t *DbCleanTask) Run(ctx context.Context) error {
	var errs []error

	// 仅在软删除保留时长为正数时清理到期墓碑；配置为 0/空时跳过，避免误删。
	if t.retentionDuration > 0 {
		cutoffTime := time.Now().Add(-t.retentionDuration).UnixMilli()

		if err := t.app.NoteService.CleanupByTime(ctx, cutoffTime); err != nil {
			errs = append(errs, err)
			t.logger.Error("cleanup failed",
				zap.String("task", t.Name()),
				zap.String("service", "NoteService"),
				zap.Error(err))
		} else {
			t.logger.Info("cleanup success",
				zap.String("task", t.Name()),
				zap.String("service", "NoteService"))
		}

		if err := t.app.FileService.CleanupByTime(ctx, cutoffTime); err != nil {
			errs = append(errs, err)
			t.logger.Error("cleanup failed",
				zap.String("task", t.Name()),
				zap.String("service", "FileService"),
				zap.Error(err))
		} else {
			t.logger.Info("cleanup success",
				zap.String("task", t.Name()),
				zap.String("service", "FileService"))
		}

		if err := t.app.SettingService.CleanupByTime(ctx, cutoffTime); err != nil {
			errs = append(errs, err)
			t.logger.Error("cleanup failed",
				zap.String("task", t.Name()),
				zap.String("service", "SettingService"),
				zap.Error(err))
		} else {
			t.logger.Info("cleanup success",
				zap.String("task", t.Name()),
				zap.String("service", "SettingService"))
		}

		// history-keep-versions 显式为 0 表示无限保留：不按到期时间裁剪正常笔记的历史，
		// 但不影响上面回收站墓碑正文的到期清理。
		if t.historyKeepVersions > 0 {
			if err := t.app.NoteHistoryService.CleanupByTime(ctx, cutoffTime, t.historyKeepVersions); err != nil {
				errs = append(errs, err)
				t.logger.Error("cleanup failed",
					zap.String("task", t.Name()),
					zap.String("service", "NoteHistoryService"),
					zap.Error(err))
			} else {
				t.logger.Info("cleanup success",
					zap.String("task", t.Name()),
					zap.String("service", "NoteHistoryService"))
			}
		}
	}

	// 清理 SyncLog（独立开关：保留时长为正数才执行）
	if t.syncLogRetentionDuration > 0 {
		syncLogCutoffTime := time.Now().Add(-t.syncLogRetentionDuration).UnixMilli()
		if err := t.app.SyncLogService.CleanupByTime(ctx, syncLogCutoffTime); err != nil {
			errs = append(errs, err)
			t.logger.Error("cleanup failed",
				zap.String("task", t.Name()),
				zap.String("service", "SyncLogService"),
				zap.Error(err))
		} else {
			t.logger.Info("cleanup success",
				zap.String("task", t.Name()),
				zap.String("service", "SyncLogService"))
		}
	}

	// 清理重复记录 (按 Path)
	if err := t.app.NoteService.CleanDuplicateNotesAll(ctx); err != nil {
		errs = append(errs, err)
		t.logger.Error("cleanup duplicate failed",
			zap.String("task", t.Name()),
			zap.String("service", "NoteService"),
			zap.Error(err))
	} else {
		t.logger.Info("cleanup duplicate success",
			zap.String("task", t.Name()),
			zap.String("service", "NoteService"))
	}

	if err := t.app.FileService.CleanDuplicateFilesAll(ctx); err != nil {
		errs = append(errs, err)
		t.logger.Error("cleanup duplicate failed",
			zap.String("task", t.Name()),
			zap.String("service", "FileService"),
			zap.Error(err))
	} else {
		t.logger.Info("cleanup duplicate success",
			zap.String("task", t.Name()),
			zap.String("service", "FileService"))
	}

	// 清理闲置数据库连接 (保持 1 小时闲置)
	t.app.Dao.CleanupConnections(time.Hour)

	if len(errs) > 0 {
		return errs[0] // 返回第一个错误
	}

	return nil
}

// NewDbCleanTask 创建清理任务
// 始终注册 DbCleanTask；SoftDeleteRetentionTime 为空或 "0" 时仅跳过到期清理，
// 同步日志清理、重复记录去重与闲置连接回收仍然运行。
func NewDbCleanTask(appContainer *app.App) (Task, error) {
	var retentionDuration time.Duration
	retentionTimeStr := appContainer.Config().App.SoftDeleteRetentionTime
	if retentionTimeStr != "" && retentionTimeStr != "0" {
		parsed, err := util.ParseDuration(retentionTimeStr)
		if err != nil {
			appContainer.Logger().Warn("invalid soft-delete-retention-time, disabling soft-delete cleanup",
				zap.String("value", retentionTimeStr),
				zap.Error(err))
		} else if parsed > 0 {
			retentionDuration = parsed
		}
	}

	// 解析同步日志保留时间：空值或 "0" 均不清理同步日志（默认值 30d 由配置层填充）；
	// 解析失败时同样跳过，避免扩大删除范围。
	var syncLogDuration time.Duration
	syncLogRetentionTimeStr := appContainer.Config().App.SyncLogRetentionTime
	if syncLogRetentionTimeStr != "" && syncLogRetentionTimeStr != "0" {
		parsed, err := util.ParseDuration(syncLogRetentionTimeStr)
		if err != nil {
			appContainer.Logger().Warn("invalid sync-log-retention-time, disabling sync log cleanup",
				zap.String("value", syncLogRetentionTimeStr),
				zap.Error(err))
		} else if parsed > 0 {
			syncLogDuration = parsed
		}
	}

	// 与 NoteHistoryService 一致：未配置默认 100，显式 0 表示无限保留。
	historyKeepVersions := 100
	if hv := appContainer.Config().App.HistoryKeepVersions; hv != nil && *hv >= 0 {
		historyKeepVersions = *hv
	}

	return &DbCleanTask{
		app:                      appContainer,
		logger:                   appContainer.Logger(),
		retentionDuration:        retentionDuration,
		syncLogRetentionDuration: syncLogDuration,
		historyKeepVersions:      historyKeepVersions,
	}, nil
}

// init 自动注册清理任务
func init() {
	RegisterWithApp(func(appContainer *app.App) (Task, error) {
		return NewDbCleanTask(appContainer)
	})
}
