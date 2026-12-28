package websocket_router

import (
	"testing"

	v1 "github.com/haierkeys/fast-note-sync-service/internal/proto/v1"
	pkgapp "github.com/haierkeys/fast-note-sync-service/pkg/app"
	"github.com/haierkeys/fast-note-sync-service/pkg/code"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
)

// 第 25 项 protobuf 补齐：CheckVersionInfo.syncRoundReport（字段 19）必须经真实
// EnSendDTOToProtobuf 编码、再由客户端侧 proto.Unmarshal 解回，且旧服务端（无字段 19）
// 解码为 false。出站 Res 构造复用 ws_sync_envelope_pageindex_test.go 的 buildEnvelopeRes。

// 真实往返：ClientInfo 应答经出站编码器后，客户端解出 syncRoundReport=true 与既有字段。
func TestProtobuf_ClientInfoCarriesSyncRoundReport(t *testing.T) {
	src := pkgapp.CheckVersionInfo{
		SyncBaselineVersion: 1,
		SyncRoundReport:     true,
		PipelineWindowUp:    3,
	}
	res := buildEnvelopeRes(code.Success.WithData(src))

	raw, err := EnSendDTOToProtobuf(ClientInfo, res)
	require.NoError(t, err)
	require.GreaterOrEqual(t, len(raw), 2)
	require.Equal(t, "pb", string(raw[:2]), "出站帧应带 pb 前缀")

	// 出站是两层信封：外层 WSMessage{type,data}，data 内才是 WSResponse。
	var outer v1.WSMessage
	require.NoError(t, proto.Unmarshal(raw[2:], &outer))
	require.Equal(t, string(ClientInfo), outer.Type)

	var env v1.WSResponse
	require.NoError(t, proto.Unmarshal(outer.Data, &env))
	require.True(t, env.Status)

	var got v1.CheckVersionInfo
	require.NoError(t, proto.Unmarshal(env.Data, &got))
	require.True(t, got.SyncRoundReport, "PB 连接必须收到 syncRoundReport=true")
	require.EqualValues(t, 1, got.SyncBaselineVersion, "既有字段不得丢失")
	require.EqualValues(t, 3, got.PipelineWindowUp)
}

// 旧服务端兼容：不带字段 19 的 CheckVersionInfo 字节，客户端解码得 false（不发 SyncRoundDone）。
func TestProtobuf_OldServerWithoutSyncRoundReportDecodesFalse(t *testing.T) {
	// 模拟旧服务端：只序列化字段 18 及之前。
	old := &v1.CheckVersionInfo{SyncBaselineVersion: 1}
	wire, err := proto.Marshal(old)
	require.NoError(t, err)
	// 确认线上字节里确实没有字段 19 的痕迹。
	require.NotContains(t, string(wire), "syncRoundReport")

	var got v1.CheckVersionInfo
	require.NoError(t, proto.Unmarshal(wire, &got))
	require.False(t, got.SyncRoundReport, "旧服务端应答解码后 syncRoundReport 必须为 false")
	require.EqualValues(t, 1, got.SyncBaselineVersion)
}

// PB 连接上的 SyncRoundDone 文本帧：JSON 载荷跳过 PB 解码、正常绑定并更新时间。
func TestProtobuf_SyncRoundDoneJSONFrameOnPBConnection(t *testing.T) {
	c, wss := newSyncRoundTestClient(t)
	RegisterProtobufHooks(wss)
	// 让连接进入"已协商 Protobuf"状态，这是 PB 客户端的真实状态。
	c.SetClientInfoForTest("n", "desktop", "1.0.0", map[string]bool{}, "newTimeMerge", true)

	msg := &pkgapp.WebSocketMessage{Type: ClientReceiveSyncRoundDone, Data: []byte(`{}`)}
	SyncRoundDone(c, msg)
	require.NotZero(t, c.LastSyncSuccessAt(), "PB 连接上的 JSON 文本帧 SyncRoundDone 必须生效")
}

// PB 连接上 SyncRoundDone 的应答：code.Success 无 data，出站走 WSResponse 信封，
// 不触碰 enSendDataPayload（无 ClientInfo/SyncRoundDone 条目也不会报错），客户端可解出成功。
func TestProtobuf_SyncRoundDoneAckEncodesAsWSEnvelope(t *testing.T) {
	res := buildEnvelopeRes(code.Success)

	raw, err := EnSendDTOToProtobuf(ClientReceiveSyncRoundDone, res)
	require.NoError(t, err)
	require.Equal(t, "pb", string(raw[:2]))

	var outer v1.WSMessage
	require.NoError(t, proto.Unmarshal(raw[2:], &outer))
	require.Equal(t, string(ClientReceiveSyncRoundDone), outer.Type)

	var env v1.WSResponse
	require.NoError(t, proto.Unmarshal(outer.Data, &env))
	require.True(t, env.Status)
	require.EqualValues(t, code.Success.Code(), env.Code)
	require.Empty(t, env.Data, "无 data 的应答信封 data 应为空")
}

// SyncRoundDone 不是 protobuf 元数据表里的动作，受限令牌下的 PB 载荷必须被识别为
// "无可提取 vault"而不是报错（requestMeta 返回 ok=false）。
func TestProtobuf_SyncRoundDoneNotInRequestMetaTable(t *testing.T) {
	_, ok := protobufRequestMetaFields[ClientReceiveSyncRoundDone]
	require.False(t, ok, "SyncRoundDone 不应在 protobufRequestMetaFields 中（无 vault/path 字段）")

	msg := &pkgapp.WebSocketMessage{Type: ClientReceiveSyncRoundDone, Data: []byte(`{}`)}
	_, ok = requestMeta(msg)
	require.False(t, ok, "JSON 载荷的 requestMeta 应返回 ok=false")
}
