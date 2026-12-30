package service_test

// 大附件显式冲突解决：采样哈希相同也要真正写入新字节。
//
// 背景：超过 util.FileHashSampleCoverage（三段采样覆盖上限 3×5 MiB）的附件只采样部分
// 字节，不同内容可能得到同一哈希。用户在冲突中显式选择“保留本地 / 保留双份”时，服务端
// 不能因采样相同就免传；该写入必须走常规的版本令牌条件提交——BaseRevision 缺失或过期
// 一律拒绝，不得绕过。常规同哈希免传、仍被完整采样的文件与旧哈希桥接保持原行为。
//
// Explicit conflict resolution on a sampled-hash large attachment must store the new
// bytes even when the sample matches, through the ordinary revision-guarded commit.

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/haierkeys/fast-note-sync-service/internal/config"
	"github.com/haierkeys/fast-note-sync-service/internal/dao"
	"github.com/haierkeys/fast-note-sync-service/internal/domain"
	"github.com/haierkeys/fast-note-sync-service/internal/dto"
	"github.com/haierkeys/fast-note-sync-service/internal/service"
	servicemocks "github.com/haierkeys/fast-note-sync-service/internal/service/mocks"
	"github.com/haierkeys/fast-note-sync-service/pkg/util"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

// largeResolvedEnv 是真实 SQLite 仓储 + 真实服务层的附件环境。
type largeResolvedEnv struct {
	svc  service.FileService
	repo domain.FileRepository
}

func newLargeResolvedEnv(t *testing.T) *largeResolvedEnv {
	t.Helper()
	t.Chdir(t.TempDir())
	require.NoError(t, os.MkdirAll(filepath.Join("storage", "database"), 0755))
	dbPath := filepath.Join("storage", "database", "db.sqlite3")
	db, err := gorm.Open(sqlite.Open(dbPath), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })
	cfg := &config.DatabaseConfig{Type: "sqlite", Path: dbPath, EnableWriteQueue: util.Ptr(false)}
	daoInst := dao.New(db, context.Background(),
		dao.WithConfig(cfg), dao.WithUserDatabaseConfig(cfg), dao.WithLogger(zap.NewNop()),
		dao.WithBleveManager(dao.NewBleveManager(util.Ptr(false), util.Ptr(false), zap.NewNop())))
	t.Cleanup(func() { daoInst.CleanupConnections(-time.Second) })

	fileRepo := dao.NewFileRepository(daoInst)
	vaultSvc := new(servicemocks.MockVaultService)
	vaultSvc.On("MustGetID", mock.Anything, int64(1), "vault").Return(int64(1), nil).Maybe()
	vaultSvc.On("UpdateFileStats", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(nil).Maybe()
	folderSvc := new(servicemocks.MockFolderService)
	folderSvc.On("SyncResourceFID", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(nil).Maybe()
	svc := service.NewFileService(nil, fileRepo, nil, vaultSvc, folderSvc, nil, nil, nil, nil)
	t.Cleanup(func() { time.Sleep(10 * time.Millisecond) })
	return &largeResolvedEnv{svc: svc, repo: fileRepo}
}

// writePayload 落盘一份确定性载荷并返回其采样哈希与路径；keepPath 是一份不会被
// DAO 搬走的原件副本（上传落库时临时文件会被移入正式存储目录）。
func writePayload(t *testing.T, size int, seed byte) (string, string, string) {
	t.Helper()
	data := make([]byte, size)
	for i := range data {
		data[i] = byte((i*29 + 7 + int(seed)) & 0xff)
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "upload.dat")
	require.NoError(t, os.WriteFile(path, data, 0o644))
	keep := filepath.Join(dir, "original.dat")
	require.NoError(t, os.WriteFile(keep, data, 0o644))
	return util.EncodeHash32Bytes(data), path, keep
}

// copyMutatedOutsideSample 复制一份载荷，只在采样区间之外改动若干字节：
// 采样哈希与原件完全相同，但字节不同。
func copyMutatedOutsideSample(t *testing.T, src string, mark byte) (string, string) {
	t.Helper()
	data, err := os.ReadFile(src)
	require.NoError(t, err)
	// 前段 5MB 之后、中段 5MB 开始之前的空隙不被采样。
	start := util.FileHashSliceSize + 1024
	for i := 0; i < 64; i++ {
		data[start+i] = mark
	}
	dst := filepath.Join(t.TempDir(), "upload.dat")
	require.NoError(t, os.WriteFile(dst, data, 0o644))
	return util.EncodeHash32Bytes(data), dst
}

// unsampledOffset 是 copyMutatedOutsideSample 改动的首个字节下标。
const unsampledOffset = util.FileHashSliceSize + 1024

const largeResolvedSize = 16 * 1024 * 1024

// TestLargeFileResolved_ThresholdBoundary 采样覆盖上限是 3×5 MiB：恰好 15 MiB 仍被完整
// 采样（同哈希即同字节），显式解决也免传；15 MiB + 1 才开始部分采样，显式解决须上传。
func TestLargeFileResolved_ThresholdBoundary(t *testing.T) {
	require.Equal(t, 15*1024*1024, util.FileHashSampleCoverage, "覆盖上限必须是三段采样之和")
	coverage := int(util.FileHashSampleCoverage)

	// 用真实哈希验证前提：覆盖上限内任意改动都会改变哈希。
	// Premise with the real hash: any change within the coverage bound changes the hash.
	full := make([]byte, coverage)
	for i := range full {
		full[i] = byte(i & 0xff)
	}
	before := util.EncodeHash32Bytes(full)
	full[coverage/2] ^= 0xff
	require.NotEqual(t, before, util.EncodeHash32Bytes(full), "15 MiB 内的字节必须全部被采样")

	for _, tc := range []struct {
		name    string
		size    int
		wantMod string
	}{
		{"exactly 15MiB is fully sampled", coverage, ""},
		{"15MiB+1 is partially sampled", coverage + 1, "UpdateContent"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := newLargeResolvedEnv(t)
			ctx := context.Background()
			hash, path, keep := writePayload(t, tc.size, 1)
			_, seeded, err := env.svc.UpdateOrCreate(ctx, 1, &dto.FileUpdateRequest{
				Vault: "vault", Path: "bound.bin", PathHash: "pb",
				ContentHash: hash, SavePath: path, Size: int64(tc.size), Ctime: 1000, Mtime: 1000,
			}, false)
			require.NoError(t, err)

			mode, _, err := env.svc.UploadCheck(ctx, 1, &dto.FileUpdateCheckRequest{
				Vault: "vault", Path: "bound.bin", PathHash: "pb", ContentHash: hash,
				Size: int64(tc.size), Ctime: 1000, Mtime: 1000,
				Baseline: &dto.BaselineCommit{HasBase: true, BaseHash: hash, BaseRevision: seeded.Revision, IsConflictResolved: true},
			})
			require.NoError(t, err)
			require.Equal(t, tc.wantMod, mode)

			// 种子落库时临时文件已被搬走；真正写入需要一份新的临时文件。
			// Seeding moved the temp file; a real write needs a fresh one.
			upload := filepath.Join(t.TempDir(), "upload.dat")
			require.NoError(t, os.WriteFile(upload, mustRead(t, keep), 0o644))
			_, done, err := env.svc.UploadComplete(ctx, 1, &dto.FileUpdateRequest{
				Vault: "vault", Path: "bound.bin", PathHash: "pb",
				ContentHash: hash, SavePath: upload, Size: int64(tc.size), Ctime: 1000, Mtime: 1000,
				Baseline: &dto.BaselineCommit{HasBase: true, BaseHash: hash, BaseRevision: seeded.Revision, IsConflictResolved: true},
			})
			require.NoError(t, err)
			if tc.wantMod == "" {
				require.Equal(t, seeded.Revision, done.Revision, "完整采样的文件显式解决仍免传")
			} else {
				require.NotEqual(t, seeded.Revision, done.Revision, "部分采样的文件显式解决必须真正写入")
			}
		})
	}
}

// mustRead 读取文件内容。
func mustRead(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	return data
}

// TestLargeFileResolved_SameSampleStoresNewBytes 同采样 + 显式解决：必须真正写入新字节并换新令牌。
func TestLargeFileResolved_SameSampleStoresNewBytes(t *testing.T) {
	env := newLargeResolvedEnv(t)
	ctx := context.Background()

	// 服务端先有一份活跃大附件（旧字节）。
	hashA, pathA, keepA := writePayload(t, largeResolvedSize, 1)
	_, seeded, err := env.svc.UpdateOrCreate(ctx, 1, &dto.FileUpdateRequest{
		Vault: "vault", Path: "big.bin", PathHash: "ph",
		ContentHash: hashA, SavePath: pathA, Size: largeResolvedSize, Ctime: 1000, Mtime: 1000,
	}, false)
	require.NoError(t, err)

	// 客户端显式解决冲突，上传采样相同但字节不同的新内容。
	hashB, pathB := copyMutatedOutsideSample(t, keepA, 0x5a)
	require.Equal(t, hashA, hashB, "前提：两份载荷必须采样相同")
	require.NotEqual(t, pathA, pathB)

	req := &dto.FileUpdateRequest{
		Vault: "vault", Path: "big.bin", PathHash: "ph",
		ContentHash: hashB, SavePath: pathB, Size: largeResolvedSize, Ctime: 1000, Mtime: 2000,
		Baseline: &dto.BaselineCommit{HasBase: true, BaseHash: hashA, BaseRevision: seeded.Revision, IsConflictResolved: true},
	}
	mode, _, err := env.svc.UploadCheck(ctx, 1, &dto.FileUpdateCheckRequest{
		Vault: "vault", Path: "big.bin", PathHash: "ph", ContentHash: hashB,
		Size: largeResolvedSize, Ctime: 1000, Mtime: 2000,
		Baseline: &dto.BaselineCommit{HasBase: true, BaseHash: hashA, BaseRevision: seeded.Revision, IsConflictResolved: true},
	})
	require.NoError(t, err)
	require.Equal(t, "UpdateContent", mode, "显式解决的同采样大附件不得免传")

	_, written, err := env.svc.UploadComplete(ctx, 1, req)
	require.NoError(t, err)
	require.NotEqual(t, seeded.Revision, written.Revision, "必须换新版本令牌")
	require.Equal(t, int64(largeResolvedSize), written.Size)

	// 磁盘上的活跃附件必须已是新字节。
	stored, err := os.ReadFile(written.SavePath)
	require.NoError(t, err)
	require.Equal(t, hashB, util.EncodeHash32Bytes(stored))
	require.Equal(t, byte(0x5a), stored[unsampledOffset], "未采样区字节必须是新内容")
}

// TestLargeFileResolved_SameMtimeStillWrites 同采样 + mtime 相同 + 显式解决：仍须写入。
func TestLargeFileResolved_SameMtimeStillWrites(t *testing.T) {
	env := newLargeResolvedEnv(t)
	ctx := context.Background()

	hashA, pathA, keepA := writePayload(t, largeResolvedSize, 1)
	_, seeded, err := env.svc.UpdateOrCreate(ctx, 1, &dto.FileUpdateRequest{
		Vault: "vault", Path: "big.bin", PathHash: "ph",
		ContentHash: hashA, SavePath: pathA, Size: largeResolvedSize, Ctime: 1000, Mtime: 1000,
	}, false)
	require.NoError(t, err)

	hashB, pathB := copyMutatedOutsideSample(t, keepA, 0x5a)
	require.Equal(t, hashA, hashB)

	_, written, err := env.svc.UploadComplete(ctx, 1, &dto.FileUpdateRequest{
		Vault: "vault", Path: "big.bin", PathHash: "ph",
		ContentHash: hashB, SavePath: pathB, Size: largeResolvedSize, Ctime: 1000, Mtime: 1000,
		Baseline: &dto.BaselineCommit{HasBase: true, BaseHash: hashA, BaseRevision: seeded.Revision, IsConflictResolved: true},
	})
	require.NoError(t, err)
	require.NotEqual(t, seeded.Revision, written.Revision, "mtime 相同也必须真正写入")

	stored, err := os.ReadFile(written.SavePath)
	require.NoError(t, err)
	require.Equal(t, byte(0x5a), stored[unsampledOffset])
}

// TestLargeFileResolved_StaleOrMissingRevisionRejected 显式解决不能绕过条件写：
// 远端以同一采样哈希写入了仅非采样区不同的字节并前移令牌后，过期与缺失的 BaseRevision
// 一律拒绝，活跃附件保持远端字节。
func TestLargeFileResolved_StaleOrMissingRevisionRejected(t *testing.T) {
	env := newLargeResolvedEnv(t)
	ctx := context.Background()

	hashA, pathA, keepA := writePayload(t, largeResolvedSize, 1)
	_, seeded, err := env.svc.UpdateOrCreate(ctx, 1, &dto.FileUpdateRequest{
		Vault: "vault", Path: "big.bin", PathHash: "ph",
		ContentHash: hashA, SavePath: pathA, Size: largeResolvedSize, Ctime: 1000, Mtime: 1000,
	}, false)
	require.NoError(t, err)
	staleRevision := seeded.Revision

	// 另一设备先做了显式解决：采样哈希不变，只有非采样区字节不同，令牌前移。
	// Another device resolved first: the sampled hash is unchanged, only bytes
	// outside the sampled slices differ, and the revision moved on.
	hashC, pathC := copyMutatedOutsideSample(t, keepA, 0x33)
	require.Equal(t, hashA, hashC, "前提：远端改动必须与基线同一采样哈希")
	_, moved, err := env.svc.UploadComplete(ctx, 1, &dto.FileUpdateRequest{
		Vault: "vault", Path: "big.bin", PathHash: "ph",
		ContentHash: hashC, SavePath: pathC, Size: largeResolvedSize, Ctime: 1000, Mtime: 3000,
		Baseline: &dto.BaselineCommit{HasBase: true, BaseHash: hashA, BaseRevision: seeded.Revision, IsConflictResolved: true},
	})
	require.NoError(t, err)
	require.NotEqual(t, staleRevision, moved.Revision)
	require.Equal(t, hashA, moved.ContentHash, "采样哈希不变而令牌前移")

	// 过期令牌与缺失令牌都报 revision_changed：服务端内容哈希仍等于基线，只是令牌已移动。
	// Both a stale and a missing token report revision_changed: the server content hash
	// still equals the baseline, only the revision has moved.
	for _, tc := range []struct {
		name     string
		revision string
	}{
		{"stale revision", staleRevision},
		{"missing revision", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			hashB, pathB := copyMutatedOutsideSample(t, keepA, 0x5a)
			require.Equal(t, hashA, hashB)
			_, _, err := env.svc.UploadComplete(ctx, 1, &dto.FileUpdateRequest{
				Vault: "vault", Path: "big.bin", PathHash: "ph",
				ContentHash: hashB, SavePath: pathB, Size: largeResolvedSize, Ctime: 1000, Mtime: 4000,
				Baseline: &dto.BaselineCommit{HasBase: true, BaseHash: hashA, BaseRevision: tc.revision, IsConflictResolved: true},
			})
			require.Error(t, err, "显式解决不得绕过版本校验")
			var conflict *dto.BaselineConflictError
			require.True(t, errors.As(err, &conflict), "实际 %v", err)
			require.Equal(t, dto.BaselineRejectRevisionMoved, conflict.Reason)
			require.Equal(t, moved.Revision, conflict.ServerRevision)

			got, err := env.repo.GetByPathHashAndPath(ctx, "ph", "big.bin", 1, 1)
			require.NoError(t, err)
			require.Equal(t, moved.Revision, got.Revision, "被拒绝的上传不得替换活跃附件")
			// 磁盘上仍是远端写入的字节，而不是本地被拒绝的字节。
			// The disk still holds the remote bytes, not the rejected local ones.
			stored, err := os.ReadFile(got.SavePath)
			require.NoError(t, err)
			require.Equal(t, byte(0x33), stored[unsampledOffset])
		})
	}
}

// TestLargeFileResolved_OrdinaryNoUploadUnchanged 常规路径不受影响：
// 非显式解决的同采样免传、显式解决的小文件免传、普通同哈希小文件免传均维持原行为。
func TestLargeFileResolved_OrdinaryNoUploadUnchanged(t *testing.T) {
	env := newLargeResolvedEnv(t)
	ctx := context.Background()

	// 大附件：非显式解决的同哈希检查仍免传。
	hashA, pathA, _ := writePayload(t, largeResolvedSize, 1)
	_, seeded, err := env.svc.UpdateOrCreate(ctx, 1, &dto.FileUpdateRequest{
		Vault: "vault", Path: "big.bin", PathHash: "ph",
		ContentHash: hashA, SavePath: pathA, Size: largeResolvedSize, Ctime: 1000, Mtime: 1000,
	}, false)
	require.NoError(t, err)

	mode, _, err := env.svc.UploadCheck(ctx, 1, &dto.FileUpdateCheckRequest{
		Vault: "vault", Path: "big.bin", PathHash: "ph", ContentHash: hashA,
		Size: largeResolvedSize, Ctime: 1000, Mtime: 1000,
		Baseline: &dto.BaselineCommit{HasBase: true, BaseHash: hashA, BaseRevision: seeded.Revision},
	})
	require.NoError(t, err)
	require.Equal(t, "", mode, "非显式解决的同采样大附件仍免传")

	_, same, err := env.svc.UploadComplete(ctx, 1, &dto.FileUpdateRequest{
		Vault: "vault", Path: "big.bin", PathHash: "ph",
		ContentHash: hashA, SavePath: pathA, Size: largeResolvedSize, Ctime: 1000, Mtime: 1000,
		Baseline: &dto.BaselineCommit{HasBase: true, BaseHash: hashA, BaseRevision: seeded.Revision},
	})
	require.NoError(t, err)
	require.Equal(t, seeded.Revision, same.Revision, "非显式解决的同采样大附件不得换令牌")

	// 显式解决的小文件：全量哈希，同哈希即同内容，仍免传。
	smallHash, smallPath, _ := writePayload(t, 1024, 4)
	_, small, err := env.svc.UpdateOrCreate(ctx, 1, &dto.FileUpdateRequest{
		Vault: "vault", Path: "small.bin", PathHash: "ps",
		ContentHash: smallHash, SavePath: smallPath, Size: 1024, Ctime: 1000, Mtime: 1000,
	}, false)
	require.NoError(t, err)
	mode, _, err = env.svc.UploadCheck(ctx, 1, &dto.FileUpdateCheckRequest{
		Vault: "vault", Path: "small.bin", PathHash: "ps", ContentHash: smallHash,
		Size: 1024, Ctime: 1000, Mtime: 1000,
		Baseline: &dto.BaselineCommit{HasBase: true, BaseHash: smallHash, BaseRevision: small.Revision, IsConflictResolved: true},
	})
	require.NoError(t, err)
	require.Equal(t, "", mode, "小文件显式解决的同哈希检查仍免传")
}
