package task

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/haierkeys/fast-note-sync-service/internal/app"
	"go.uber.org/zap"
)

// defaultTempFileMaxAge 临时文件默认保留时长
const defaultTempFileMaxAge = 2 * time.Hour

// FileSessionTempCleanTask 临时文件清理任务
type FileSessionTempCleanTask struct {
	firstRun bool
	app      *app.App
	logger   *zap.Logger
	tempPath string
	// retention 临时文件最长保留时长，<=0 时使用默认 2h
	retention time.Duration
	// now 时钟注入（测试用），为 nil 时使用 time.Now
	now func() time.Time
}

// Name 任务名称
func (t *FileSessionTempCleanTask) Name() string {
	return "FileSessionTempClean"
}

// LoopInterval 执行间隔 (0 表示不进行周期性执行)
func (t *FileSessionTempCleanTask) LoopInterval() time.Duration {
	return 0
}

// IsStartupRun 是否立即执行一次
func (t *FileSessionTempCleanTask) IsStartupRun() bool {
	return true
}

// Run 执行清理任务
func (t *FileSessionTempCleanTask) Run(ctx context.Context) error {
	t.firstRun = false

	tempDir := t.tempPath
	if tempDir == "" {
		tempDir = "storage/temp"
	}
	tempDir = filepath.Clean(tempDir)

	// 检查目录是否存在，不存在则创建并直接返回成功
	info, err := os.Lstat(tempDir)
	if os.IsNotExist(err) {
		if err = os.MkdirAll(tempDir, 0754); err != nil {
			t.logger.Error("task log",
				zap.String("task", t.Name()),
				zap.String("path", tempDir),
				zap.Error(err))
			return err
		}
		return nil
	}
	if err != nil {
		t.logger.Error("task log",
			zap.String("task", t.Name()),
			zap.String("type", "startupRun"),
			zap.String("path", tempDir),
			zap.String("msg", "failed"),
			zap.Error(err))
		return err
	}

	// 不跟随符号链接：临时目录本身是链接时跳过清理，避免误删链接目标内容
	if info.Mode()&os.ModeSymlink != 0 {
		t.logger.Warn("task log",
			zap.String("task", t.Name()),
			zap.String("type", "startupRun"),
			zap.String("path", tempDir),
			zap.String("msg", "skip symlink"))
		return nil
	}

	if !info.IsDir() {
		err = fmt.Errorf("temp path is not a directory: %s", tempDir)
		t.logger.Error("task log",
			zap.String("task", t.Name()),
			zap.String("type", "startupRun"),
			zap.String("path", tempDir),
			zap.String("msg", "failed"),
			zap.Error(err))
		return err
	}

	retention := t.retention
	if retention <= 0 {
		retention = defaultTempFileMaxAge
	}
	now := time.Now
	if t.now != nil {
		now = t.now
	}
	cutoff := now().Add(-retention)

	// 按龄清理：只删除过期文件及清理后变空的旧目录，保留根目录、保留期内文件和新目录
	if err = cleanStaleTempDir(tempDir, cutoff); err != nil {
		t.logger.Error("task log",
			zap.String("task", t.Name()),
			zap.String("type", "startupRun"),
			zap.String("path", tempDir),
			zap.String("msg", "failed"),
			zap.Error(err))
		return err
	}

	t.logger.Info("task log",
		zap.String("task", t.Name()),
		zap.String("type", "startupRun"),
		zap.String("msg", "success"))

	return nil
}

// cleanStaleTempDir 递归清理 tempDir 下修改时间严格早于 cutoff 的普通文件，
// 并移除清理后已为空且自身修改时间早于 cutoff 的旧目录。
// 根目录始终保留；不跟随符号链接；非空目录与新目录不删除。
func cleanStaleTempDir(tempDir string, cutoff time.Time) error {
	root := filepath.Clean(tempDir)
	// 拒绝误配为服务工作目录或它的任意上级（包括文件系统根目录）。
	wd, err := os.Getwd()
	if err != nil {
		return err
	}
	info, err := os.Lstat(root)
	if err != nil {
		return err
	}
	for dir := wd; ; dir = filepath.Dir(dir) {
		ancestor, err := os.Stat(dir)
		if err != nil {
			return err
		}
		if os.SameFile(info, ancestor) {
			return fmt.Errorf("refusing to clean working directory or its parent: %s", root)
		}
		if filepath.Dir(dir) == dir {
			break
		}
	}
	var staleDirs []string

	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if path == root {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return err
		}
		// 不跟随符号链接，也不删除链接本身
		if info.Mode()&os.ModeSymlink != 0 {
			return nil
		}
		if info.IsDir() {
			if info.ModTime().Before(cutoff) {
				staleDirs = append(staleDirs, path)
			}
			return nil
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		if info.ModTime().Before(cutoff) {
			if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}

	// 逆序遍历（先子目录后父目录），只移除清理后为空的旧目录
	for i := len(staleDirs) - 1; i >= 0; i-- {
		entries, err := os.ReadDir(staleDirs[i])
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return err
		}
		if len(entries) > 0 {
			continue
		}
		if err := os.Remove(staleDirs[i]); err != nil && !os.IsNotExist(err) {
			return err
		}
	}

	return nil
}

// NewFileSessionTempCleanTask 创建临时文件清理任务
func NewFileSessionTempCleanTask(appContainer *app.App) (Task, error) {
	return &FileSessionTempCleanTask{
		firstRun:  true,
		app:       appContainer,
		logger:    appContainer.Logger(),
		tempPath:  appContainer.Config().App.TempPath,
		retention: defaultTempFileMaxAge,
	}, nil
}

func init() {
	RegisterWithApp(func(appContainer *app.App) (Task, error) {
		return NewFileSessionTempCleanTask(appContainer)
	})
}
