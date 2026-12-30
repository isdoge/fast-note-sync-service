package websocket_router

// 大附件显式冲突解决的路由层边界：
//   - 断线接收：同采样大文件 + 客户端旧令牌 → 下发下载，而不是只回 Mtime；
//   - 会话边界：显式解决的大附件总是新建会话，普通请求不复用该会话；
//   - 小文件与同令牌场景保持原行为。

import (
	"testing"

	"github.com/haierkeys/fast-note-sync-service/internal/app"
	"github.com/haierkeys/fast-note-sync-service/internal/dto"
	svcmocks "github.com/haierkeys/fast-note-sync-service/internal/service/mocks"
	pkgapp "github.com/haierkeys/fast-note-sync-service/pkg/app"
	"github.com/haierkeys/fast-note-sync-service/pkg/util"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

const largeFileSize = 16 * 1024 * 1024

// largeFileSyncPeer 构造一个服务端有活跃文件、哈希与本地相同的场景。
func largeFileSyncPeer(t *testing.T, size int64, revision string) (*app.App, *pkgapp.WebsocketClient, <-chan string) {
	t.Helper()
	fileSvc := new(svcmocks.MockFileService)
	fileSvc.On("ListByLastTime", mock.Anything, int64(1), mock.Anything).
		Return([]*dto.FileDTO{{
			ID: 9, Path: "big.bin", PathHash: "fh", ContentHash: "S1", Size: size,
			Revision: revision, Action: "create", Mtime: 1000, UpdatedTimestamp: 100,
		}}, nil)
	vaultSvc := new(svcmocks.MockVaultService)
	vaultSvc.On("GetOrCreate", mock.Anything, int64(1), "vault").Return(nil, nil).Maybe()
	testApp := app.NewTestApp(&app.Services{FileService: fileSvc, VaultService: vaultSvc})
	testApp.Config().App.SyncDownChunkNum = 10
	c, messages := baselineNotePeer(t, testApp)
	return testApp, c, messages
}

// TestFileSyncBaseline_LargeFileStaleRevision 断线接收边界：部分采样大文件 + 客户端旧令牌
// 下发下载；恰好 15 MiB、令牌一致、服务端令牌为空、客户端令牌为空都维持只回 Mtime。
func TestFileSyncBaseline_LargeFileStaleRevision(t *testing.T) {
	coverage := int64(util.FileHashSampleCoverage)
	for _, tc := range []struct {
		name           string
		size           int64
		serverRevision string
		clientRevision string
		want           WebSocketSendAction
	}{
		{"large file, stale client revision", largeFileSize, testRevisionV2, testRevisionV1, FileSyncUpdate},
		{"large file, matching revision", largeFileSize, testRevisionV2, testRevisionV2, FileSyncMtime},
		{"large file, empty client revision", largeFileSize, testRevisionV2, "", FileSyncMtime},
		{"large file, empty server revision", largeFileSize, "", testRevisionV1, FileSyncMtime},
		{"exactly 15MiB is fully sampled", coverage, testRevisionV2, testRevisionV1, FileSyncMtime},
		{"15MiB+1 is partially sampled", coverage + 1, testRevisionV2, testRevisionV1, FileSyncUpdate},
	} {
		t.Run(tc.name, func(t *testing.T) {
			testApp, c, messages := largeFileSyncPeer(t, tc.size, tc.serverRevision)
			context := "large-stale-" + tc.name

			NewFileWSHandler(testApp).doFileSyncBaseline(c, &dto.FileSyncRequest{
				Context: context, Vault: "vault",
				Files: []dto.FileSyncCheckRequest{{
					Path: "big.bin", PathHash: "fh", ContentHash: "S1", Size: tc.size, Mtime: 1000,
					BaseHash: "S1", BaseRevision: tc.clientRevision,
				}},
			})

			syncDeleteMessage(t, messages, string(FileSyncEnd))
			entry := baselineQueue(t, context, "file")
			require.Equal(t, tc.want, entry.MessageQueue[0].Action)
			if tc.want == FileSyncUpdate {
				download, ok := entry.MessageQueue[0].Data.(dto.FileSyncModifyMessage)
				require.True(t, ok)
				require.Equal(t, tc.serverRevision, download.Revision)
				require.Equal(t, tc.size, download.Size)
			}
		})
	}
}

// TestUploadSession_LargeFileResolvedNeverReused 显式解决大附件的会话边界：
// 它自己总是新建；普通请求不会复用它；它也不会复用普通半包。
func TestUploadSession_LargeFileResolvedNeverReused(t *testing.T) {
	a := app.NewTestApp(&app.Services{})
	a.Config().App.TempPath = t.TempDir()
	c := newWSPathTestClient(a)
	t.Cleanup(c.WsCancel)
	h := NewFileWSHandler(a)

	resolvedState := baselineClientState{LocalHash: "same", HasBase: true, BaseHash: "same", BaseRevision: testRevisionV1, IsConflictResolved: true, IsFile: true}
	plainState := baselineClientState{LocalHash: "same", HasBase: true, BaseHash: "same", BaseRevision: testRevisionV1, IsFile: true}

	// 1. 普通半包先在；显式解决请求不得复用它，必须新建并清掉旧会话。
	plain, err := h.handleFileUploadSessionCreateWithBaseline(c, "v", "a.bin", "h", "same", largeFileSize, 1000, 2000, "ctx", plainState)
	require.NoError(t, err)
	t.Cleanup(plain.Cleanup)

	resolved, err := h.handleFileUploadSessionCreateWithBaseline(c, "v", "a.bin", "h", "same", largeFileSize, 1000, 2000, "ctx", resolvedState)
	require.NoError(t, err)
	t.Cleanup(resolved.Cleanup)
	require.NotEqual(t, plain.ID, resolved.ID, "显式解决大附件必须新建会话")
	require.Nil(t, c.Server.GetSession(c.User.ID, plain.ID), "旧的普通半包必须被清理")
	require.True(t, resolved.largeFileResolvedSession())

	// 2. 普通请求随后到达：不得复用显式解决会话。
	plain2, err := h.handleFileUploadSessionCreateWithBaseline(c, "v", "a.bin", "h", "same", largeFileSize, 1000, 2000, "ctx", plainState)
	require.NoError(t, err)
	t.Cleanup(plain2.Cleanup)
	require.NotEqual(t, resolved.ID, plain2.ID, "普通请求不得复用显式解决会话")

	// 3. 恰好 15 MiB 的显式解决不触发该规则（仍被完整采样）：仍按常规复用。
	// Exactly 15 MiB is still fully sampled, so an explicit resolution keeps normal reuse.
	bound1, err := h.handleFileUploadSessionCreateWithBaseline(c, "v", "b.bin", "h2", "same", int64(util.FileHashSampleCoverage), 1000, 2000, "ctx", resolvedState)
	require.NoError(t, err)
	t.Cleanup(bound1.Cleanup)
	bound2, err := h.handleFileUploadSessionCreateWithBaseline(c, "v", "b.bin", "h2", "same", int64(util.FileHashSampleCoverage), 1000, 3000, "ctx", resolvedState)
	require.NoError(t, err)
	require.Same(t, bound1, bound2, "完整采样的文件显式解决保持常规复用")
}

// TestLargeFileResolvedSession_Threshold 判定阈值是三段采样覆盖上限 3×5 MiB：
// 恰好 15 MiB 不触发，15 MiB + 1 才触发。
func TestLargeFileResolvedSession_Threshold(t *testing.T) {
	require.Equal(t, 3*util.FileHashSliceSize, util.FileHashSampleCoverage)
	s := &FileUploadBinaryChunkSession{IsConflictResolved: true}
	require.False(t, s.largeFileResolvedSession(), "大小为 0 不算大文件")
	s.Size = util.FileHashThreshold + 1
	require.False(t, s.largeFileResolvedSession(), "刚过采样起点（10 MiB）仍被完整采样，不触发")
	s.Size = util.FileHashSampleCoverage
	require.False(t, s.largeFileResolvedSession(), "恰好 15 MiB 仍被完整采样，不触发")
	s.Size = util.FileHashSampleCoverage + 1
	require.True(t, s.largeFileResolvedSession(), "15 MiB + 1 开始部分采样，触发")
	s.IsConflictResolved = false
	require.False(t, s.largeFileResolvedSession(), "非显式解决不算")
}
