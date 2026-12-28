package websocket_router

import (
	"testing"
	"time"

	internalapp "github.com/haierkeys/fast-note-sync-service/internal/app"
	pkgapp "github.com/haierkeys/fast-note-sync-service/pkg/app"
	"go.uber.org/zap"
)

// 第 25 项：管理员 ws_clients 新增 lastSeenAt / lastSyncSuccessAt。
// lastSyncSuccessAt 只能由客户端明确上报的 SyncRoundDone 写入；lastSeenAt 复用连接活动时间。

func newSyncRoundTestClient(t *testing.T) (*pkgapp.WebsocketClient, *pkgapp.WebsocketServer) {
	t.Helper()
	testApp := internalapp.NewTestApp(&internalapp.Services{})
	wss := pkgapp.NewWebsocketServer(pkgapp.WSConfig{}, testApp)
	return wss.NewTestClient(1), wss
}

// 上报前 lastSyncSuccessAt 为 0；上报后为当前 Unix 毫秒；再次上报更新为更晚的值。
func TestSyncRoundDone_UpdatesLastSyncSuccessAt(t *testing.T) {
	c, _ := newSyncRoundTestClient(t)
	if got := c.LastSyncSuccessAt(); got != 0 {
		t.Fatalf("上报前 lastSyncSuccessAt 应为 0，实际 %d", got)
	}

	before := time.Now().UnixMilli()
	SyncRoundDone(c, &pkgapp.WebSocketMessage{Type: ClientReceiveSyncRoundDone, Data: []byte(`{}`)})
	first := c.LastSyncSuccessAt()
	if first < before || first > time.Now().UnixMilli() {
		t.Fatalf("上报后 lastSyncSuccessAt 应为当前毫秒时间，实际 %d", first)
	}

	time.Sleep(2 * time.Millisecond)
	SyncRoundDone(c, &pkgapp.WebSocketMessage{Type: ClientReceiveSyncRoundDone, Data: []byte(`{"vault":"vault-a"}`)})
	if second := c.LastSyncSuccessAt(); second <= first {
		t.Fatalf("再次上报应更新为更晚时间，first=%d second=%d", first, second)
	}
}

// 载荷不是 JSON 对象（如数组）时返回参数错误且不更新时间。
func TestSyncRoundDone_InvalidPayloadDoesNotUpdate(t *testing.T) {
	c, _ := newSyncRoundTestClient(t)

	SyncRoundDone(c, &pkgapp.WebSocketMessage{Type: ClientReceiveSyncRoundDone, Data: []byte(`[1,2]`)})
	if got := c.LastSyncSuccessAt(); got != 0 {
		t.Fatalf("非法载荷不得更新 lastSyncSuccessAt，实际 %d", got)
	}
}

// SyncRoundDone 不映射任何 RBAC 功能点（任何已认证权限范围都可上报）。
func TestSyncRoundDone_HasNoRBACFunction(t *testing.T) {
	if fn := resolveRBACFunction(ClientReceiveSyncRoundDone); fn != "" {
		t.Fatalf("SyncRoundDone 不应映射 RBAC 功能点，实际 %q", fn)
	}
}

// 受限令牌发送不带 vault 的 SyncRoundDone 必须放行（连接级、用户级消息）。
func TestSyncRoundDone_RestrictedTokenPassesWithoutVault(t *testing.T) {
	c, _ := newSyncRoundTestClient(t)
	c.Vaults = "vault-a"
	msg := &pkgapp.WebSocketMessage{Type: ClientReceiveSyncRoundDone, Data: []byte(`{}`)}
	if !checkVaultAccess(c, msg, zap.NewNop()) {
		t.Fatal("受限令牌发送不带 vault 的 SyncRoundDone 应放行")
	}
}

// 未认证连接（User 为 nil）在到达 handler 之前被认证拦截器拒绝。
func TestSyncRoundDone_UnauthenticatedRejectedByInterceptor(t *testing.T) {
	c, _ := newSyncRoundTestClient(t)
	c.User = nil
	msg := &pkgapp.WebSocketMessage{Type: ClientReceiveSyncRoundDone, Data: []byte(`{}`)}
	if checkAuth(c, msg, zap.NewNop()) {
		t.Fatal("未认证连接的 SyncRoundDone 必须被拦截器拒绝")
	}
}

// 完整拦截器链对已认证、受限令牌、不带 vault 的 SyncRoundDone 放行。
func TestSyncRoundDone_FullInterceptorPasses(t *testing.T) {
	testApp := internalapp.NewTestApp(&internalapp.Services{})
	wss := pkgapp.NewWebsocketServer(pkgapp.WSConfig{}, testApp)
	c := wss.NewTestClient(1)
	c.Vaults = "vault-a"
	interceptor := NewMessageInterceptor(testApp)
	msg := &pkgapp.WebSocketMessage{Type: ClientReceiveSyncRoundDone, Data: []byte(`{}`)}
	if !interceptor(c, msg) {
		t.Fatal("完整拦截器链应对已认证受限令牌的 SyncRoundDone 放行")
	}
}

// GetClients 导出 lastSeenAt 与 lastSyncSuccessAt；未上报时 lastSyncSuccessAt 为 0。
// lastSeenAt 的纳秒转毫秒与零值保护由 pkg/app 包内测试覆盖（需访问私有 lastPongAt）。
func TestGetClients_ExportLastSyncSuccess(t *testing.T) {
	c, wss := newSyncRoundTestClient(t)
	wss.AddClient(c)
	defer wss.RemoveClient(nil)

	clients := wss.GetClients()
	if len(clients) != 1 {
		t.Fatalf("期望 1 个客户端，实际 %d", len(clients))
	}
	if clients[0].LastSyncSuccessAt != 0 {
		t.Fatalf("未上报时 lastSyncSuccessAt 应为 0，实际 %d", clients[0].LastSyncSuccessAt)
	}

	c.MarkSyncRoundSuccess()
	clients = wss.GetClients()
	if clients[0].LastSyncSuccessAt == 0 {
		t.Fatal("上报后 GetClients 导出的 lastSyncSuccessAt 不应为 0")
	}
}
