package app

// 第 25 项：ws_clients 导出 lastSeenAt / lastSyncSuccessAt。
// 本文件在包内，以便直接写私有 lastPongAt 验证纳秒到毫秒的转换与零值保护。

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
)

// lastPongAt 为零（未经 Run/PingLoop 初始化）时 lastSeenAt 必须保持 0，不能变成 1970。
func TestGetClients_LastSeenAtZeroStaysZero(t *testing.T) {
	w := NewWebsocketServer(WSConfig{}, &negotiationApp{logger: zap.NewNop()})
	c := w.NewTestClient(1)
	w.AddClient(c)
	defer w.RemoveClient(nil)

	info := w.GetClients()[0]
	require.Zero(t, info.LastSeenAt, "lastPongAt 为零时 lastSeenAt 应为 0")
}

// lastPongAt 为 Unix 纳秒；导出的 lastSeenAt 必须是毫秒量级且与之对应。
func TestGetClients_LastSeenAtConvertedToMillis(t *testing.T) {
	w := NewWebsocketServer(WSConfig{}, &negotiationApp{logger: zap.NewNop()})
	c := w.NewTestClient(1)
	w.AddClient(c)
	defer w.RemoveClient(nil)

	want := time.Now().Truncate(time.Millisecond)
	c.lastPongAt.Store(want.UnixNano())

	info := w.GetClients()[0]
	require.Equal(t, want.UnixMilli(), info.LastSeenAt, "lastSeenAt 应为 lastPongAt 的毫秒值")
}

// 契约字段名：lastSeenAt、lastSyncSuccessAt，均为 Unix 毫秒整数。
func TestWSClientInfo_JSONFieldNames(t *testing.T) {
	b, err := json.Marshal(WSClientInfo{LastSeenAt: 1700000000000, LastSyncSuccessAt: 1700000000001})
	require.NoError(t, err)

	var m map[string]any
	require.NoError(t, json.Unmarshal(b, &m))
	require.Equal(t, float64(1700000000000), m["lastSeenAt"])
	require.Equal(t, float64(1700000000001), m["lastSyncSuccessAt"])

	// 零值序列化为 0（而非 null 或省略），便于客户端按「0 = 未知」处理。
	b, err = json.Marshal(WSClientInfo{})
	require.NoError(t, err)
	require.Contains(t, string(b), `"lastSeenAt":0`)
	require.Contains(t, string(b), `"lastSyncSuccessAt":0`)
}

// 单项提交路径不触碰 lastSyncSuccessAt：只有 MarkSyncRoundSuccess 写入。
func TestLastSyncSuccessAt_OnlyWrittenByExplicitReport(t *testing.T) {
	c := (&WebsocketServer{}).NewTestClient(1)

	// 模拟心跳/数据帧刷新活动时间（OnMessage 所做的）。
	c.lastPongAt.Store(time.Now().UnixNano())
	require.Zero(t, c.LastSyncSuccessAt(), "活动时间刷新不得影响 lastSyncSuccessAt")

	c.MarkSyncRoundSuccess()
	require.NotZero(t, c.LastSyncSuccessAt())
}

// ClientInfo 应答数据源必须广告 syncRoundReport=true，且 JSON 字段名为 syncRoundReport。
func TestCheckVersionInfo_SyncRoundReportJSON(t *testing.T) {
	b, err := json.Marshal(CheckVersionInfo{SyncRoundReport: true})
	require.NoError(t, err)
	require.Contains(t, string(b), `"syncRoundReport":true`)
}

// 真实 ClientInfo 处理器在最小容器上可完整执行（应答经 ToResponse 写入空连接后
// 安全失败，故以不 panic 验证接线）。
func TestClientInfo_HandlerRunsOnMinimalApp(t *testing.T) {
	app := &negotiationApp{logger: zap.NewNop()}
	w := NewWebsocketServer(WSConfig{}, app)
	c := w.NewTestClient(1)

	msg := &WebSocketMessage{
		Type: "ClientInfo",
		Data: []byte(`{"name":"n","type":"desktop","version":"1.0.0"}`),
	}
	require.NotPanics(t, func() { w.ClientInfo(c, msg) })
}
