package websocket_router

import (
	pkgapp "github.com/haierkeys/fast-note-sync-service/pkg/app"
	"github.com/haierkeys/fast-note-sync-service/pkg/code"
)

// SyncRoundReportRequest is the optional payload of the SyncRoundDone action. Every field is
// optional: the report is connection-level and bound to the authenticated user, so an empty
// JSON object is a valid report.
// SyncRoundReportRequest 是 SyncRoundDone 动作的可选载荷。所有字段均可省略：该上报是连接级
// 动作、绑定已认证用户，空 JSON 对象也是合法上报。
type SyncRoundReportRequest struct {
	Vault string `json:"vault"`
}

// SyncRoundDone records that the client finished a whole sync round successfully.
//
// This is the only writer of WebsocketClient.lastSyncSuccessAt: the server never infers a
// successful sync round from single-item commits (NoteModify / FileUpload / ...), because a
// round that uploaded nothing can still be a complete success and a round with commits can
// still end in conflict. State is in-memory only and dies with the connection.
//
// Registration goes through the regular authenticated path (Use + interceptor), so an
// unauthenticated connection is rejected before reaching here. The action maps to no RBAC
// function, so any authenticated scope may report. It is listed in vaultOptionalMessageTypes,
// so a vault-restricted token may report without a vault field.
//
// SyncRoundDone 记录客户端一整轮同步已成功完成。
//
// 它是 WebsocketClient.lastSyncSuccessAt 的唯一写入点：服务端绝不从单项提交
// （NoteModify / FileUpload 等）推断整轮成功，因为没有任何上传的一轮也可以是完整成功，
// 有提交的一轮也可能以冲突收尾。状态仅存于内存，随连接断开而消失。
//
// 注册走常规已认证路径（Use + 拦截器），未认证连接在到达这里之前就被拒绝。该动作不映射
// 任何 RBAC 功能点，任何已认证权限范围都可上报。它已列入 vaultOptionalMessageTypes，
// 受库限制的令牌无需携带 vault 字段也能上报。
func SyncRoundDone(c *pkgapp.WebsocketClient, msg *pkgapp.WebSocketMessage) {
	// Bind for uniform JSON/Protobuf handling and error reporting; nothing is required.
	// 统一走 JSON/Protobuf 绑定与错误回报路径；没有必填字段。
	params := &SyncRoundReportRequest{}
	if ok, errs := c.BindAndValidWithAction(msg.Type, msg.Data, params); !ok {
		c.ToResponse(code.ErrorInvalidParams.WithDetails(errs.ErrorsToString()), msg.Type)
		return
	}

	c.MarkSyncRoundSuccess()
	c.ToResponse(code.Success, msg.Type)
}
