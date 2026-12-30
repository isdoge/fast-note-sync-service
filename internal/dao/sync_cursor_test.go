package dao

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/haierkeys/fast-note-sync-service/internal/config"
	"github.com/haierkeys/fast-note-sync-service/internal/domain"
	"github.com/haierkeys/fast-note-sync-service/internal/model"
	"github.com/haierkeys/fast-note-sync-service/internal/synccursor"
	"github.com/haierkeys/fast-note-sync-service/pkg/util"
	"github.com/haierkeys/fast-note-sync-service/pkg/writequeue"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

const cursorTestUID = int64(1)
const cursorTestVaultID = int64(10)

// setupSyncCursorEnv 为 *Dao 搭建 SQLite 临时工作区。useQueue=true 时注入真实写队列管理器，
// 覆盖 ExecuteWrite 的队列路径；false 时走直接写路径。
// setupSyncCursorEnv sets up a temporary SQLite workspace for *Dao. useQueue=true injects a
// real write queue manager to cover the queue path of ExecuteWrite; false covers the direct path.
func setupSyncCursorEnv(t *testing.T, useQueue bool) (*Dao, *gorm.DB, func()) {
	t.Helper()
	tempDir, err := os.MkdirTemp("", "fast-note-sync-service-synccursor-test-*")
	require.NoError(t, err)

	origWd, err := os.Getwd()
	require.NoError(t, err)
	require.NoError(t, os.Chdir(tempDir))
	require.NoError(t, os.MkdirAll(filepath.Join("storage", "database"), 0755))

	dbPath := filepath.Join("storage", "database", "db.sqlite3")
	absDb, err := filepath.Abs(dbPath)
	require.NoError(t, err)
	dsn := "file:///" + strings.TrimPrefix(filepath.ToSlash(absDb), "/") + "?_pragma=foreign_keys(1)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=busy_timeout(10000)"
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)

	dbCfg := &config.DatabaseConfig{
		Type:             "sqlite",
		Path:             dbPath,
		EnableWriteQueue: util.Ptr(useQueue),
	}
	logger := zap.NewNop()
	// noteRepository.Create 会走 FTS 入队，必须注入（禁用状态的）BleveManager，与 FTS 测试搭法一致。
	// noteRepository.Create enqueues FTS; inject a disabled BleveManager like the FTS tests do.
	opts := []DaoOption{
		WithConfig(dbCfg),
		WithUserDatabaseConfig(dbCfg),
		WithLogger(logger),
		WithBleveManager(NewBleveManager(util.Ptr(false), util.Ptr(false), logger)),
	}
	var wqm *writequeue.Manager
	if useQueue {
		wqConfig := writequeue.DefaultConfig()
		wqConfig.QueueCapacity = 100
		wqConfig.WriteTimeout = 5 * time.Second
		wqConfig.IdleTimeout = 5 * time.Second
		wqm = writequeue.New(&wqConfig, logger)
		opts = append(opts, WithWriteQueueManager(wqm))
	}
	daoInst := New(db, context.Background(), opts...)

	cleanup := func() {
		if wqm != nil {
			_ = wqm.Shutdown(context.Background())
		}
		if sqlDB, err := db.DB(); err == nil {
			_ = sqlDB.Close()
		}
		_ = os.Chdir(origWd)
		_ = os.RemoveAll(tempDir)
	}
	return daoInst, db, cleanup
}

func cursorTestNote(path string) *domain.Note {
	return &domain.Note{
		VaultID:     cursorTestVaultID,
		Action:      domain.NoteActionCreate,
		Path:        path,
		PathHash:    path,
		Content:     "old",
		ContentHash: util.EncodeHash32("old"),
		Size:        3,
		Mtime:       2000,
		Ctime:       1000,
	}
}

// pauseNoteCreate 在 note 表 create 前阻塞，直到 release 关闭；返回已进入回调的信号通道。
// pauseNoteCreate blocks before a note-table create until release is closed; returns a channel
// that is closed once the callback has been entered.
func pauseNoteCreate(t *testing.T, db *gorm.DB, release <-chan struct{}) <-chan struct{} {
	t.Helper()
	entered := make(chan struct{})
	var once bool
	require.NoError(t, db.Callback().Create().Before("gorm:create").Register("synccursor-pause", func(tx *gorm.DB) {
		if tx.Statement.Table != "note" {
			return
		}
		if !once {
			once = true
			close(entered)
		}
		<-release
	}))
	return entered
}

// requireCursorAtNow 断言 uid 的水位已回到“无在途写”状态（now-1 附近），即计数已全部释放。
func requireCursorAtNow(t *testing.T, uid int64) {
	t.Helper()
	before := time.Now().UnixMilli()
	cursor := synccursor.BeforeRead(uid)
	after := time.Now().UnixMilli()
	require.GreaterOrEqual(t, cursor, before-1, "uid=%d 水位 %d 仍被已释放的写压低", uid, cursor)
	require.LessOrEqual(t, cursor, after-1, "uid=%d 水位 %d 超出当前时间", uid, cursor)
}

// TestSyncCursor_LateCommitIsNotSkipped 复现“写事务先取时间戳、提交晚于本轮游标”的遗漏：
// 写入在回调内取好 UpdatedTimestamp 后被阻塞，此时并发读取出水位。放行并提交后，
// 用该水位做严格 > 查询必须返回这一行。写队列开/关两条路径各验一次。
func TestSyncCursor_LateCommitIsNotSkipped(t *testing.T) {
	for _, useQueue := range []bool{false, true} {
		name := "direct"
		if useQueue {
			name = "queue"
		}
		t.Run(name, func(t *testing.T) {
			d, _, cleanup := setupSyncCursorEnv(t, useQueue)
			defer cleanup()
			r := NewNoteRepository(d)
			ctx := context.Background()
			require.NoError(t, d.ResolveDB("user_"+fmt.Sprint(cursorTestUID)).AutoMigrate(&model.Note{}))

			release := make(chan struct{})
			entered := pauseNoteCreate(t, d.ResolveDB("user_1"), release)

			done := make(chan error, 1)
			go func() {
				_, err := r.Create(ctx, cursorTestNote("a.md"), cursorTestUID)
				done <- err
			}()
			select {
			case <-entered:
			case <-time.After(2 * time.Second):
				close(release)
				t.Fatal("写入未进入 create 回调")
			}

			// 写已取时间戳但尚未提交；此时读游标
			time.Sleep(3 * time.Millisecond)
			cursor := synccursor.BeforeRead(cursorTestUID)
			before, err := r.ListByUpdatedTimestampMeta(ctx, cursor, cursorTestVaultID, cursorTestUID)
			require.NoError(t, err)
			require.Empty(t, before, "未提交前严格 > 查询不应看到该行")

			close(release)
			require.NoError(t, <-done)

			// 提交后用同一水位做严格 > 查询：必须能读到晚提交的行
			after, err := r.ListByUpdatedTimestampMeta(ctx, cursor, cursorTestVaultID, cursorTestUID)
			require.NoError(t, err)
			require.Len(t, after, 1, "晚提交的行不能被下一轮增量跳过")
			require.Greater(t, after[0].UpdatedTimestamp, cursor, "行时间戳必须严格大于水位才能被下轮读到")
		})
	}
}

type errCursorTest string

func (e errCursorTest) Error() string { return string(e) }

// TestSyncCursor_ReleaseOnWriteError 验证 fn 返回错误时在途计数被释放，不污染后续水位。
func TestSyncCursor_ReleaseOnWriteError(t *testing.T) {
	for _, useQueue := range []bool{false, true} {
		name := "direct"
		if useQueue {
			name = "queue"
		}
		t.Run(name, func(t *testing.T) {
			d, _, cleanup := setupSyncCursorEnv(t, useQueue)
			defer cleanup()
			r := &noteRepository{dao: d, customPrefixKey: "user_"}

			boom := errCursorTest("boom")
			err := d.ExecuteWrite(context.Background(), cursorTestUID, r, func(*gorm.DB) error { return boom })
			require.ErrorIs(t, err, boom)
			requireCursorAtNow(t, cursorTestUID)
		})
	}
}

// TestSyncCursor_ReleaseOnCancelWhileQueued 验证排队等待时调用方取消：fn 未执行则不登记；
// 被占住的写放行后水位不残留。
func TestSyncCursor_ReleaseOnCancelWhileQueued(t *testing.T) {
	d, _, cleanup := setupSyncCursorEnv(t, true)
	defer cleanup()
	r := NewNoteRepository(d)
	require.NoError(t, d.ResolveDB("user_"+fmt.Sprint(cursorTestUID)).AutoMigrate(&model.Note{}))

	// 先占住队列：第一个写阻塞在 create 回调里
	release := make(chan struct{})
	entered := pauseNoteCreate(t, d.ResolveDB("user_1"), release)
	first := make(chan error, 1)
	go func() {
		_, err := r.Create(context.Background(), cursorTestNote("first.md"), cursorTestUID)
		first <- err
	}()
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		close(release)
		t.Fatal("首个写入未进入回调")
	}

	// 第二个写排队，调用方已取消：fn 不执行，不应登记
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := r.Create(ctx, cursorTestNote("second.md"), cursorTestUID)
	require.Error(t, err)

	// 放行首个写并等待完成，然后水位应干净
	close(release)
	require.NoError(t, <-first)
	time.Sleep(3 * time.Millisecond)
	requireCursorAtNow(t, cursorTestUID)
}

// TestSyncCursor_RetryReleasesPerAttempt 验证 ExecuteWriteWithRetry 遇 SQLite 锁错误多次重试时，
// 登记只发生一次且必然释放（重试循环在 run 内部，不重复登记）。
func TestSyncCursor_RetryReleasesPerAttempt(t *testing.T) {
	d, _, cleanup := setupSyncCursorEnv(t, false)
	defer cleanup()
	r := &noteRepository{dao: d, customPrefixKey: "user_"}

	attempts := 0
	err := d.ExecuteWriteWithRetry(context.Background(), cursorTestUID, r, func(*gorm.DB) error {
		attempts++
		// 与 WithRetry 的判定保持一致：只有锁错误才会重试
		return errCursorTest("database is locked")
	})
	require.Error(t, err)
	require.Equal(t, 5, attempts, "应重试到上限 5 次")
	requireCursorAtNow(t, cursorTestUID)
}

// TestSyncCursor_ConcurrentWritersAndReaders 验证并发写入与并发读游标不产生竞争、不泄漏计数。
func TestSyncCursor_ConcurrentWritersAndReaders(t *testing.T) {
	d, _, cleanup := setupSyncCursorEnv(t, true)
	defer cleanup()
	r := NewNoteRepository(d)
	require.NoError(t, d.ResolveDB("user_"+fmt.Sprint(cursorTestUID)).AutoMigrate(&model.Note{}))

	const writers = 20
	var wg sync.WaitGroup
	for i := 0; i < writers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, _ = r.Create(context.Background(), cursorTestNote(fmt.Sprintf("n%d.md", i)), cursorTestUID)
		}(i)
	}
	var readers sync.WaitGroup
	stop := make(chan struct{})
	for i := 0; i < 4; i++ {
		readers.Add(1)
		go func() {
			defer readers.Done()
			for {
				select {
				case <-stop:
					return
				default:
					_ = synccursor.BeforeRead(cursorTestUID)
					time.Sleep(time.Millisecond)
				}
			}
		}()
	}
	wg.Wait()
	close(stop)
	readers.Wait()
	time.Sleep(3 * time.Millisecond)
	requireCursorAtNow(t, cursorTestUID)
}

// TestSyncCursor_UIDIsolation 验证水位按 uid 隔离：uid=2 的在途写不影响 uid=1。
func TestSyncCursor_UIDIsolation(t *testing.T) {
	d, _, cleanup := setupSyncCursorEnv(t, false)
	defer cleanup()
	r := NewNoteRepository(d)
	require.NoError(t, d.ResolveDB("user_2").AutoMigrate(&model.Note{}))

	release := make(chan struct{})
	entered := make(chan struct{})
	var once bool
	require.NoError(t, d.ResolveDB("user_2").Callback().Create().Before("gorm:create").Register("synccursor-iso", func(tx *gorm.DB) {
		if tx.Statement.Table != "note" {
			return
		}
		if !once {
			once = true
			close(entered)
		}
		<-release
	}))
	done := make(chan error, 1)
	go func() {
		_, err := r.Create(context.Background(), cursorTestNote("b.md"), 2)
		done <- err
	}()
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		close(release)
		t.Fatal("uid=2 写入未进入回调")
	}
	time.Sleep(3 * time.Millisecond)

	// uid=2 被压低，uid=1 不受影响
	before := time.Now().UnixMilli()
	c1 := synccursor.BeforeRead(cursorTestUID)
	c2 := synccursor.BeforeRead(2)
	after := time.Now().UnixMilli()
	require.GreaterOrEqual(t, c1, before-1)
	require.LessOrEqual(t, c1, after-1)
	require.Less(t, c2, before-1, "uid=2 有在途写，水位应被压低")

	close(release)
	require.NoError(t, <-done)
}
