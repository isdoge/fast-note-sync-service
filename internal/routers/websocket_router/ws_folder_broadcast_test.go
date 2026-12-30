package websocket_router

// 基线模式目录广播：
// - 批量同步真实新建空目录时必须实时广播 FolderSyncModify（只写库不广播会让在线对端
//   直到下一轮全量同步才看到空目录）；
// - 幂等命中（Unchanged）不广播，仍由下方循环回传当前版本；
// - FolderDelete 丢失 ACK 重放时，服务层幂等命中，回执与版本照常返回但不重复广播。

import (
	"testing"
	"time"

	"github.com/haierkeys/fast-note-sync-service/internal/app"
	"github.com/haierkeys/fast-note-sync-service/internal/dto"
	svcmocks "github.com/haierkeys/fast-note-sync-service/internal/service/mocks"
	pkgapp "github.com/haierkeys/fast-note-sync-service/pkg/app"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

// newFolderBaselineBroadcastFixture 构造基线连接 c 与已声明库的在线对端 other。
func newFolderBaselineBroadcastFixture(t *testing.T, folderSvc *svcmocks.MockFolderService) (*FolderWSHandler, *pkgapp.WebsocketClient, <-chan string, *pkgapp.WebsocketClient, <-chan string) {
	t.Helper()
	folderSvc.On("WithClient", mock.Anything, mock.Anything, mock.Anything).Return(folderSvc).Maybe()
	vaultSvc := new(svcmocks.MockVaultService)
	vaultSvc.On("GetOrCreate", mock.Anything, int64(1), "vault").Return(nil, nil).Maybe()
	testApp := app.NewTestApp(&app.Services{FolderService: folderSvc, VaultService: vaultSvc})
	testApp.Config().App.SyncDownChunkNum = 10

	c, messages := baselineNotePeer(t, testApp)
	other, otherMessages := newSyncDeletePeer(t, testApp)
	declareVaultForTest(t, other, "vault")
	c.UserClients = pkgapp.ConnStorage{nil: other}
	return NewFolderWSHandler(testApp), c, messages, other, otherMessages
}

// requireNoBroadcast 断言对端在短窗口内收不到任何消息。
func requireNoBroadcast(t *testing.T, otherMessages <-chan string, msg string) {
	t.Helper()
	select {
	case got := <-otherMessages:
		t.Fatalf("%s：对端不应收到广播，实际收到 %s", msg, got)
	case <-time.After(100 * time.Millisecond):
	}
}

// TestFolderSyncBaseline_NewFolderBroadcastsModify 覆盖基线批量同步真实新建空目录：
// 在线对端必须收到一次带 revision 的 FolderSyncModify。
func TestFolderSyncBaseline_NewFolderBroadcastsModify(t *testing.T) {
	folderSvc := new(svcmocks.MockFolderService)
	folderSvc.On("ListByUpdatedTimestamp", mock.Anything, int64(1), "vault", int64(0)).
		Return([]*dto.FolderDTO{}, nil)
	folderSvc.On("GetPathsMetaBatch", mock.Anything, int64(1), "vault", []string{"manual/mdir"}).
		Return(map[string]*dto.FolderDTO{}, nil)
	folderSvc.On("UpdateOrCreate", mock.Anything, int64(1), mock.MatchedBy(func(req *dto.FolderCreateRequest) bool {
		return req.Path == "manual/mdir"
	})).Return(&dto.FolderDTO{
		Path: "manual/mdir", PathHash: "mh", Revision: testRevisionV2,
		Ctime: 1000, Mtime: 1000, UpdatedTimestamp: 100,
	}, nil).Once()
	h, c, messages, _, otherMessages := newFolderBaselineBroadcastFixture(t, folderSvc)
	const context = "baseline-folder-broadcast"

	h.doFolderSyncBaseline(c, &dto.FolderSyncRequest{
		Context: context, Vault: "vault",
		Folders: []dto.FolderSyncCheckRequest{{Path: "manual/mdir", PathHash: "mh", Mtime: 1000}},
	})

	data := syncDeleteMessage(t, otherMessages, string(FolderSyncModify))["data"].(map[string]any)
	require.Equal(t, "manual/mdir", data["path"])
	require.Equal(t, testRevisionV2, data["revision"])
	require.Equal(t, float64(100), data["lastTime"])

	// 真实写入已由广播覆盖，不应再进分页队列重复下发。
	end := syncDeleteMessage(t, messages, string(FolderSyncEnd))["data"].(map[string]any)
	require.Equal(t, float64(0), end["needModifyCount"])
	if entry, ok := syncDownloadGet(1, context, "folder"); ok {
		require.Empty(t, entry.MessageQueue, "已广播的新建目录不得再进分页队列")
	}
	folderSvc.AssertExpectations(t)
}

// TestFolderSyncBaseline_UnchangedFolderDoesNotBroadcast 覆盖幂等命中：清单查询后由
// 另一端创建的目录，UpdateOrCreate 返回 Unchanged，不得再次广播，仍走下方循环回传版本。
func TestFolderSyncBaseline_UnchangedFolderDoesNotBroadcast(t *testing.T) {
	folderSvc := new(svcmocks.MockFolderService)
	folderSvc.On("ListByUpdatedTimestamp", mock.Anything, int64(1), "vault", int64(0)).
		Return([]*dto.FolderDTO{}, nil)
	folderSvc.On("GetPathsMetaBatch", mock.Anything, int64(1), "vault", []string{"docs"}).
		Return(map[string]*dto.FolderDTO{}, nil)
	folderSvc.On("UpdateOrCreate", mock.Anything, int64(1), mock.Anything).
		Return(&dto.FolderDTO{
			Path: "docs", PathHash: "dh", Revision: testRevisionV2,
			Ctime: 1000, Mtime: 1000, UpdatedTimestamp: 100, Unchanged: true,
		}, nil).Once()
	h, c, messages, _, otherMessages := newFolderBaselineBroadcastFixture(t, folderSvc)

	h.doFolderSyncBaseline(c, &dto.FolderSyncRequest{
		Context: t.Name(), Vault: "vault",
		Folders: []dto.FolderSyncCheckRequest{{Path: "docs", PathHash: "dh", Mtime: 1000}},
	})

	requireNoBroadcast(t, otherMessages, "幂等命中不得广播")
	end := syncDeleteMessage(t, messages, string(FolderSyncEnd))["data"].(map[string]any)
	require.Equal(t, float64(1), end["needModifyCount"], "幂等命中仍须回传当前版本供客户端建立基线")
	queue := baselineQueue(t, t.Name(), "folder").MessageQueue
	require.Len(t, queue, 1)
	require.Equal(t, FolderSyncModify, queue[0].Action)
	require.Equal(t, testRevisionV2, queue[0].Data.(dto.FolderSyncModifyMessage).Revision)
	folderSvc.AssertExpectations(t)
}

// TestFolderDelete_AckReplayDoesNotRebroadcast 覆盖删除回执丢失后的重放：服务层
// 幂等命中返回 Unchanged，发起端仍收到成功回执与当前版本，对端不再收到第二次删除。
func TestFolderDelete_AckReplayDoesNotRebroadcast(t *testing.T) {
	folderSvc := new(svcmocks.MockFolderService)
	deleted := &dto.FolderDTO{
		Path: "docs", PathHash: "dh", Revision: testRevisionV2,
		Ctime: 1000, Mtime: 2000, UpdatedTimestamp: 200,
	}
	folderSvc.On("Delete", mock.Anything, int64(1), mock.Anything).Return(deleted, nil)
	h, c, messages, _, otherMessages := newFolderBaselineBroadcastFixture(t, folderSvc)
	req := dto.FolderDeleteRequest{Vault: "vault", Path: "docs", PathHash: "dh", BaseRevision: testRevisionV1}

	// 首次删除：真实写入，回执 + 广播。
	h.FolderDelete(c, wsMsg("FolderDelete", req))
	ack := syncDeleteMessage(t, messages, string(FolderDeleteAck))["data"].(map[string]any)
	require.Equal(t, testRevisionV2, ack["revision"])
	require.Equal(t, float64(200), ack["lastTime"])
	data := syncDeleteMessage(t, otherMessages, string(FolderSyncDelete))["data"].(map[string]any)
	require.Equal(t, "docs", data["path"])
	require.Equal(t, testRevisionV2, data["revision"])

	// 丢失回执后重放：服务层幂等命中（墓碑），回执与版本不变，对端不再收到删除。
	deleted.Unchanged = true
	h.FolderDelete(c, wsMsg("FolderDelete", req))
	ack = syncDeleteMessage(t, messages, string(FolderDeleteAck))["data"].(map[string]any)
	require.Equal(t, testRevisionV2, ack["revision"], "重放必须返回当前版本，版本不得随重放变化")
	require.Equal(t, float64(200), ack["lastTime"])
	requireNoBroadcast(t, otherMessages, "重放不得重复广播删除")
	folderSvc.AssertNumberOfCalls(t, "Delete", 2)
}
