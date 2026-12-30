package task

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/haierkeys/fast-note-sync-service/internal/app"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
)

func writeTempTestFile(t *testing.T, path string, mtime time.Time) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte("data"), 0o644))
	require.NoError(t, os.Chtimes(path, mtime, mtime))
}

func setTempTestDirTime(t *testing.T, path string, mtime time.Time) {
	t.Helper()
	require.NoError(t, os.Chtimes(path, mtime, mtime))
}

func TestFileSessionTempCleanRejectsWorkingTree(t *testing.T) {
	root := t.TempDir()
	work := filepath.Join(root, "app")
	file := filepath.Join(work, "keep.db")
	writeTempTestFile(t, file, time.Now().Add(-24*time.Hour))
	t.Chdir(work)
	for _, dir := range []string{".", root} {
		require.Error(t, cleanStaleTempDir(dir, time.Now()))
		require.FileExists(t, file)
	}
}

func TestFileSessionTempCleanRunStaleOnly(t *testing.T) {
	base := time.Now().Truncate(time.Second)
	retention := 2 * time.Hour
	cutoff := base.Add(-retention)
	old := cutoff.Add(-time.Hour)
	recent := cutoff.Add(time.Hour)

	root := t.TempDir()
	external := t.TempDir()

	// 根目录下：过期文件、保留期内文件、恰好等于 cutoff 的文件
	oldFile := filepath.Join(root, "old-upload.part")
	newFile := filepath.Join(root, "new-upload.part")
	exactFile := filepath.Join(root, "exact-cutoff.part")
	writeTempTestFile(t, oldFile, old)
	writeTempTestFile(t, newFile, recent)
	writeTempTestFile(t, exactFile, cutoff)

	// 旧目录 + 仅旧文件：文件删完后目录变空且旧，应整目录删除
	oldDir := filepath.Join(root, "old-session")
	writeTempTestFile(t, filepath.Join(oldDir, "chunk-1"), old)
	setTempTestDirTime(t, oldDir, old)

	// 旧目录 + 新文件：非空目录保留，新文件保留
	oldDirWithNew := filepath.Join(root, "old-session-active")
	newInOld := filepath.Join(oldDirWithNew, "chunk-new")
	writeTempTestFile(t, newInOld, recent)
	setTempTestDirTime(t, oldDirWithNew, old)

	// 新目录 + 旧文件：只删旧文件，新目录保留
	newDir := filepath.Join(root, "new-session")
	oldInNew := filepath.Join(newDir, "chunk-old")
	writeTempTestFile(t, oldInNew, old)
	setTempTestDirTime(t, newDir, recent)

	// 空的新目录保留
	emptyNewDir := filepath.Join(root, "empty-new")
	require.NoError(t, os.MkdirAll(emptyNewDir, 0o755))
	setTempTestDirTime(t, emptyNewDir, recent)

	// 嵌套旧目录链：子目录删空后父目录也变空且旧，应一并移除
	nestedParent := filepath.Join(root, "nested")
	nestedChild := filepath.Join(nestedParent, "child")
	writeTempTestFile(t, filepath.Join(nestedChild, "chunk-old"), old)
	setTempTestDirTime(t, nestedChild, old)
	setTempTestDirTime(t, nestedParent, old)

	// 符号链接文件指向外部旧文件：不跟随、不删除链接与目标
	externalOld := filepath.Join(external, "external-old")
	writeTempTestFile(t, externalOld, old)
	linkFile := filepath.Join(root, "link-file")
	require.NoError(t, os.Symlink(externalOld, linkFile))

	// 符号链接目录指向外部目录：不进入、不删除外部内容
	externalDir := filepath.Join(external, "external-dir")
	externalNested := filepath.Join(externalDir, "external-nested-old")
	writeTempTestFile(t, externalNested, old)
	setTempTestDirTime(t, externalDir, old)
	linkDir := filepath.Join(root, "link-dir")
	require.NoError(t, os.Symlink(externalDir, linkDir))

	task := &FileSessionTempCleanTask{
		logger:    zap.NewNop(),
		tempPath:  root,
		retention: retention,
		now:       func() time.Time { return base },
	}
	require.NoError(t, task.Run(context.Background()))

	// 根目录保留
	info, err := os.Stat(root)
	require.NoError(t, err)
	require.True(t, info.IsDir())

	// 过期文件删除；保留期内与恰好等于 cutoff 的文件保留
	_, err = os.Lstat(oldFile)
	require.True(t, os.IsNotExist(err), "expired file must be removed")
	_, err = os.Stat(newFile)
	require.NoError(t, err)
	_, err = os.Stat(exactFile)
	require.NoError(t, err)

	// 旧空目录删除；非空旧目录、新目录、空新目录保留
	_, err = os.Lstat(oldDir)
	require.True(t, os.IsNotExist(err), "stale empty dir must be removed")
	_, err = os.Stat(newInOld)
	require.NoError(t, err)
	_, err = os.Stat(newDir)
	require.NoError(t, err)
	_, err = os.Lstat(oldInNew)
	require.True(t, os.IsNotExist(err), "expired file inside new dir must be removed")
	_, err = os.Stat(emptyNewDir)
	require.NoError(t, err)

	// 嵌套旧目录链整体移除
	_, err = os.Lstat(nestedParent)
	require.True(t, os.IsNotExist(err), "stale nested dirs must be removed")

	// 符号链接未跟随：链接本身和外部目标均保留
	_, err = os.Lstat(linkFile)
	require.NoError(t, err)
	_, err = os.Stat(externalOld)
	require.NoError(t, err)
	_, err = os.Lstat(linkDir)
	require.NoError(t, err)
	_, err = os.Stat(externalNested)
	require.NoError(t, err)
	_, err = os.Stat(externalDir)
	require.NoError(t, err)
}

func TestFileSessionTempCleanRunCreatesMissingDir(t *testing.T) {
	root := filepath.Join(t.TempDir(), "temp")
	task := &FileSessionTempCleanTask{logger: zap.NewNop(), tempPath: root}
	require.NoError(t, task.Run(context.Background()))
	info, err := os.Stat(root)
	require.NoError(t, err)
	require.True(t, info.IsDir())
}

func TestFileSessionTempCleanRunSkipsSymlinkRoot(t *testing.T) {
	base := time.Now().Truncate(time.Second)
	external := t.TempDir()
	oldFile := filepath.Join(external, "old.part")
	writeTempTestFile(t, oldFile, base.Add(-3*time.Hour))

	linkRoot := filepath.Join(t.TempDir(), "temp-link")
	require.NoError(t, os.Symlink(external, linkRoot))

	task := &FileSessionTempCleanTask{
		logger:    zap.NewNop(),
		tempPath:  linkRoot,
		retention: 2 * time.Hour,
		now:       func() time.Time { return base },
	}
	require.NoError(t, task.Run(context.Background()))

	// 根目录是符号链接时跳过清理，链接与外部内容均不动
	_, err := os.Lstat(linkRoot)
	require.NoError(t, err)
	_, err = os.Stat(oldFile)
	require.NoError(t, err)
}

func TestFileSessionTempCleanConstructorAndRegistry(t *testing.T) {
	dir := t.TempDir()
	a := app.NewTestApp(&app.Services{})
	a.Config().App.TempPath = dir

	var registered Task
	for _, factory := range GetFactoriesWithApp() {
		candidate, err := factory(a)
		require.NoError(t, err)
		if candidate != nil && candidate.Name() == "FileSessionTempClean" {
			registered = candidate
			break
		}
	}
	require.NotNil(t, registered, "temp cleanup task must be registered")
	require.Equal(t, time.Duration(0), registered.LoopInterval())
	require.True(t, registered.IsStartupRun())

	oldFile := filepath.Join(dir, "old.part")
	writeTempTestFile(t, oldFile, time.Now().Add(-3*time.Hour))
	newFile := filepath.Join(dir, "new.part")
	writeTempTestFile(t, newFile, time.Now())

	require.NoError(t, registered.Run(context.Background()))
	_, err := os.Lstat(oldFile)
	require.True(t, os.IsNotExist(err))
	_, err = os.Stat(newFile)
	require.NoError(t, err)
}
