package service

// GET /api/file?rangeRevision=<revision> 的服务层约定：
// rangeRevision 非空时必须与附件当前 revision 严格相等，否则返回 ErrRangeRevisionMismatch
// （接口层映射为 HTTP 412）；相等时放行并把 revision 原样带回供接口层构造强 ETag。
// 不带 rangeRevision 的旧请求不经过该判定，不持锁也不打开文件，行为不变。
//
// 带 rangeRevision 的读路径在与 UpdateOrCreate 同一把按路径互斥锁内完成“查库 → 版本核对 → os.Open”，
// 使上传落盘的 rename 顶替无法插入这三步之间。

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/haierkeys/fast-note-sync-service/internal/domain"
	domainmocks "github.com/haierkeys/fast-note-sync-service/internal/domain/mocks"
	"github.com/haierkeys/fast-note-sync-service/internal/dto"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

const rangeRevCurrent = "0123456789abcdef0123456789abcdef"

// rangeFixture 构造一个活跃附件行（revision 固定）及其服务
func rangeFixture(t *testing.T, savePath, revision string) (*fileService, *domainmocks.MockFileRepository, *domain.File) {
	t.Helper()
	file := &domain.File{
		ID:          1,
		VaultID:     1,
		Path:        "a.bin",
		PathHash:    "ph",
		Action:      domain.FileActionCreate,
		ContentHash: "hash",
		SavePath:    savePath,
		Size:        16,
		Mtime:       1000,
		Revision:    revision,
	}
	repo := new(domainmocks.MockFileRepository)
	repo.On("GetByPathHashAndPath", mock.Anything, "ph", "a.bin", int64(1), int64(1)).Return(file, nil)

	svc := NewFileService(nil, repo, nil, stubVaultService{}, nil, nil, nil, nil, nil).(*fileService)
	return svc, repo, file
}

func rangeRevGetRequest(rangeRevision string) *dto.FileGetRequest {
	return &dto.FileGetRequest{Vault: "vault", Path: "a.bin", PathHash: "ph", RangeRevision: rangeRevision}
}

// TestGetContentInfo_RangeRevision_Match：revision 严格相等时放行、返回已打开句柄并带回当前 revision
func TestGetContentInfo_RangeRevision_Match(t *testing.T) {
	p := filepath.Join(t.TempDir(), "file.dat")
	require.NoError(t, os.WriteFile(p, []byte("0123456789abcdef"), 0o644))

	svc, repo, _ := rangeFixture(t, p, rangeRevCurrent)
	_, _, _, _, _, rev, f, err := svc.GetContentInfo(context.Background(), 1, rangeRevGetRequest(rangeRevCurrent))
	require.NoError(t, err)
	require.Equal(t, rangeRevCurrent, rev, "必须把当前 revision 原样带回供接口层构造强 ETag")
	require.NotNil(t, f, "带 rangeRevision 时必须返回已在锁内打开的句柄")
	defer f.Close()

	buf := make([]byte, 16)
	n, err := f.Read(buf)
	require.NoError(t, err)
	require.Equal(t, 16, n)
	require.Equal(t, "0123456789abcdef", string(buf), "句柄读到的必须是查到版本那份字节")
	repo.AssertExpectations(t)
}

// TestGetContentInfo_RangeRevision_Mismatch：revision 不等时返回哨兵错误，不开文件、不泄漏路径
func TestGetContentInfo_RangeRevision_Mismatch(t *testing.T) {
	svc, repo, _ := rangeFixture(t, "/tmp/should/not/be/opened", rangeRevCurrent)

	savePath, _, _, _, _, _, f, err := svc.GetContentInfo(context.Background(), 1, rangeRevGetRequest("ffffffffffffffffffffffffffffffff"))
	require.ErrorIs(t, err, ErrRangeRevisionMismatch, "revision 不等必须返回 ErrRangeRevisionMismatch")
	require.Empty(t, savePath, "不匹配时不得返回文件路径")
	require.Nil(t, f, "不匹配时不得打开文件")
	repo.AssertExpectations(t)
}

// TestGetContentInfo_RangeRevision_StrictNoLooseMatch：严格相等——大小写、前缀、空白都不算匹配
func TestGetContentInfo_RangeRevision_StrictNoLooseMatch(t *testing.T) {
	svc, _, _ := rangeFixture(t, "/tmp/x", rangeRevCurrent)

	for _, bad := range []string{
		"0123456789ABCDEF0123456789abcdef", // 大小写不同
		"0123456789abcdef",                 // 前缀
		" " + rangeRevCurrent,              // 前导空白
		rangeRevCurrent + " ",              // 尾随空白
	} {
		_, _, _, _, _, _, _, err := svc.GetContentInfo(context.Background(), 1, rangeRevGetRequest(bad))
		require.ErrorIs(t, err, ErrRangeRevisionMismatch, "rangeRevision=%q 不应被宽松匹配", bad)
	}
}

// TestGetContentInfo_RangeRevision_EmptySkipsCheck：不带 rangeRevision 的旧请求不做版本判定、
// 不持锁、不打开文件，即使 revision 为空行也照常返回
func TestGetContentInfo_RangeRevision_EmptySkipsCheck(t *testing.T) {
	svc, repo, _ := rangeFixture(t, "/tmp/x", "")
	_, _, _, _, _, rev, f, err := svc.GetContentInfo(context.Background(), 1, rangeRevGetRequest(""))
	require.NoError(t, err, "不带 rangeRevision 不得触发版本判定")
	require.Equal(t, "", rev)
	require.Nil(t, f, "旧请求不打开文件，由接口层自行 os.Open")
	repo.AssertExpectations(t)
}

// TestGetContentInfo_RangeRevision_NotFoundWins：文件不存在时优先报 not found，而不是 412
// （rangeRevision 判定只对本来就能下载的文件生效，不改变 404 类错误的优先级）
func TestGetContentInfo_RangeRevision_NotFoundWins(t *testing.T) {
	repo := new(domainmocks.MockFileRepository)
	repo.On("GetByPathHashAndPath", mock.Anything, "ph", "a.bin", int64(1), int64(1)).Return(nil, nil)
	repo.On("GetByPathLike", mock.Anything, "a.bin", int64(1), int64(1)).Return(nil, nil)
	svc := NewFileService(nil, repo, nil, stubVaultService{}, nil, nil, nil, nil, nil).(*fileService)

	_, _, _, _, _, _, _, err := svc.GetContentInfo(context.Background(), 1, rangeRevGetRequest(rangeRevCurrent))
	require.Error(t, err)
	require.False(t, errors.Is(err, ErrRangeRevisionMismatch), "不存在的文件不应报 412")
	repo.AssertExpectations(t)
}

// TestGetContentInfo_RangeRevision_LockedAcrossLookupAndOpen 是防竞态核心用例。
//
// 协调者指出的窗口：GetContentInfo 查到旧 revision 之后、os.Open 之前，若同路径被 rename 顶替，
// 读侧会“返回旧 revision 却打开新字节”。本用例把该窗口人为撑到最大（mock 查库后在 channel 上
// 暂停，直到写方开始尝试拿锁），然后同时放行一个按写侧同一 key 持锁并真实 os.Rename 的写方。
//
// 断言的不变量：读侧返回的 revision 与句柄读到的字节必须属于同一版本——
//   - 读侧先拿到锁：返回旧 revision，句柄读到旧字节（写方的 rename 被挡在锁外，直到读侧打开完成）；
//   - 写方先拿到锁：读侧查到新 revision，因 rangeRevision 不匹配返回 ErrRangeRevisionMismatch。
//
// 两种结果都合法；唯一被禁止的是“旧 revision + 新字节”。
func TestGetContentInfo_RangeRevision_LockedAcrossLookupAndOpen(t *testing.T) {
	dir := t.TempDir()
	oldBytes := []byte("OLD-VERSION-BYTES")
	newBytes := []byte("NEW-VERSION-BYTES") // 与旧版本等长，模拟“同长度改动”
	finalPath := filepath.Join(dir, "file.dat")
	tmpPath := filepath.Join(dir, "upload.tmp")
	require.NoError(t, os.WriteFile(finalPath, oldBytes, 0o644))
	require.NoError(t, os.WriteFile(tmpPath, newBytes, 0o644))

	revOld := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	revNew := "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"

	svc, repo, row := rangeFixture(t, finalPath, revOld)

	// 查库完成后卡住，把“查到版本 → os.Open”的窗口撑开；读到 lookupDone 后写方才开始抢锁。
	lookupDone := make(chan struct{})
	releaseLookup := make(chan struct{})
	repo.ExpectedCalls = nil
	repo.On("GetByPathHashAndPath", mock.Anything, "ph", "a.bin", int64(1), int64(1)).
		Run(func(mock.Arguments) {
			close(lookupDone)
			<-releaseLookup
		}).
		Return(row, nil) // row 是指针：写方 rename 后改 row.Revision，读侧在锁内查库即看到新版本

	type readResult struct {
		rev  string
		body string
		err  error
	}
	readCh := make(chan readResult, 1)
	go func() {
		_, _, _, _, _, rev, f, err := svc.GetContentInfo(context.Background(), 1, rangeRevGetRequest(revOld))
		if err != nil {
			readCh <- readResult{err: err}
			return
		}
		defer f.Close()
		buf := make([]byte, len(oldBytes))
		_, _ = f.Read(buf)
		readCh <- readResult{rev: rev, body: string(buf)}
	}()

	// 等读侧确实已经查到旧 revision（正卡在窗口里）
	select {
	case <-lookupDone:
	case <-time.After(5 * time.Second):
		t.Fatal("reader never reached the lookup/open window")
	}

	// 写方：按写侧同一 key 持锁并真实 rename 顶替 file.dat，然后把行推进到新 revision。
	// 这正是 UpdateOrCreate 在锁内做的事。
	writeDone := make(chan struct{})
	go func() {
		defer close(writeDone)
		unlock := svc.kmu.Lock(fileWriteLockKey(1, 1, "a.bin"))
		defer unlock()
		require.NoError(t, os.Rename(tmpPath, finalPath))
		row.Revision = revNew
	}()

	// 放行读侧继续执行 os.Open。此时写方已在等锁或已持锁，二者必居其一。
	close(releaseLookup)

	var res readResult
	select {
	case res = <-readCh:
	case <-time.After(5 * time.Second):
		t.Fatal("reader did not finish")
	}
	select {
	case <-writeDone:
	case <-time.After(5 * time.Second):
		t.Fatal("writer did not finish")
	}

	if res.err != nil {
		// 写方先持锁：读侧在锁内看到新 revision，必须 412，且不得带句柄。
		require.ErrorIs(t, res.err, ErrRangeRevisionMismatch,
			"writer won the lock: reader must observe the new revision and get a mismatch")
		return
	}
	// 读侧先持锁：返回旧 revision，句柄必须是旧字节——rename 被挡在锁外，直到读侧打开完成。
	require.Equal(t, revOld, res.rev)
	require.Equal(t, string(oldBytes), res.body,
		"reader won the lock: returned revision %s but handle read %q — rename slipped between lookup and open", res.rev, res.body)
}

// TestGetContentInfo_RangeRevision_WriteLockBlocksReader：写方持有同 key 锁期间，带 rangeRevision
// 的读必须阻塞等待，而不是绕过锁先查库再开文件。这直接证明读侧确实在用写侧的锁。
func TestGetContentInfo_RangeRevision_WriteLockBlocksReader(t *testing.T) {
	p := filepath.Join(t.TempDir(), "file.dat")
	require.NoError(t, os.WriteFile(p, []byte("0123456789abcdef"), 0o644))
	svc, _, _ := rangeFixture(t, p, rangeRevCurrent)

	unlock := svc.kmu.Lock(fileWriteLockKey(1, 1, "a.bin")) // 模拟 UpdateOrCreate 正在写同一路径

	done := make(chan error, 1)
	go func() {
		_, _, _, _, _, _, f, err := svc.GetContentInfo(context.Background(), 1, rangeRevGetRequest(rangeRevCurrent))
		if f != nil {
			_ = f.Close()
		}
		done <- err
	}()

	select {
	case err := <-done:
		t.Fatalf("reader returned (%v) while the writer held the per-path lock: read path is not using the write lock", err)
	case <-time.After(150 * time.Millisecond):
		// 期望：读侧被锁挡住
	}

	unlock()
	select {
	case err := <-done:
		require.NoError(t, err, "reader must proceed once the writer releases the lock")
	case <-time.After(5 * time.Second):
		t.Fatal("reader still blocked after the writer released the lock")
	}
}

// TestGetContentInfo_NoRangeRevision_NotLockedByWriter：对照——不带 rangeRevision 的旧读路径不受写锁
// 影响，保持旧行为（否则会给所有普通下载引入同路径写入的等待）。
func TestGetContentInfo_NoRangeRevision_NotLockedByWriter(t *testing.T) {
	svc, _, _ := rangeFixture(t, "/tmp/x", rangeRevCurrent)

	unlock := svc.kmu.Lock(fileWriteLockKey(1, 1, "a.bin"))
	defer unlock()

	done := make(chan error, 1)
	go func() {
		_, _, _, _, _, _, _, err := svc.GetContentInfo(context.Background(), 1, rangeRevGetRequest(""))
		done <- err
	}()

	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(2 * time.Second):
		t.Fatal("legacy read must not wait on the per-path write lock")
	}
}
