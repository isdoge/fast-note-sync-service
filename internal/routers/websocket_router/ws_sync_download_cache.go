package websocket_router

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/haierkeys/fast-note-sync-service/internal/dto"
	pkgapp "github.com/haierkeys/fast-note-sync-service/pkg/app"
	"github.com/haierkeys/fast-note-sync-service/pkg/code"
	"github.com/haierkeys/fast-note-sync-service/pkg/logger"
	"github.com/haierkeys/fast-note-sync-service/pkg/workerpool"
	"go.uber.org/zap"
)

// syncDownloadEntry 单个类型的分页下载缓存条目
// key 格式："{uid}_{context}_{type}"，例如 "1_uuid-xxx_note"、"1_uuid-xxx_file"
type syncDownloadEntry struct {
	mu           sync.Mutex            // 互斥锁保护并发读取与翻页
	UID          int64                 // 用户 ID，用于多用户缓存隔离
	Context      string                // 同步上下文
	TypeName     string                // 同步类型 "note" | "file" | "setting" | "folder"
	Vault        string                // 仓库名称
	MessageQueue []dto.WSQueuedMessage // 待发送的全部明细队列
	PageSize     int                   // 每页大小

	// SentPage/AckedPage/Window 是下行窗口流水线的状态机（同步流水线设计 §4.2），
	// 替代旧版 CurrentPage 的"发送游标"单一角色。
	// SentPage/AckedPage/Window form the download window pipeline state machine
	// (sync pipeline design §4.2), replacing the old CurrentPage's single "send cursor" role.
	SentPage  int // 已发出的页数，即下一待发页码 (0-indexed) // number of pages sent so far = next page index to send
	AckedPage int // 已确认处理完的最高连续页 + 1，初始 0 // highest confirmed contiguous page + 1, initial 0
	Window    int // 本连接协商的 W_down；0 = stop-and-wait（回滚开关） // negotiated W_down for this connection; 0 = stop-and-wait (rollback switch)

	UpdatedAt   time.Time       // 更新时间（需在 mu 保护下读写） // last update time (guarded by mu)
	ConnDone    <-chan struct{} // 创建该条目的连接关闭信号（WsCtx.Done()）；连接存活期间不受 TTL 驱逐
	completedAt time.Time       // 全页 ACK 完成后的轻量墓碑时间；短期保留以应答重复 ACK

	// FillContent 可选：当消息队列中携带了未填充正文的笔记（WSQueuedMessage.NoteID != 0）时，
	// 由构造 entry 的一方（ws_note.go）注入的按需读取函数。sendSyncPage 在发送某一页前，
	// 仅为该页内需要填充正文的消息并发调用它，避免把全部待发笔记正文一次性物化进内存。
	FillContent func(ctx context.Context, noteID int64) (*dto.NoteDTO, error)
}

// totalPages returns the number of pages MessageQueue splits into at PageSize.
// totalPages 返回 MessageQueue 按 PageSize 切分后的总页数。
func (e *syncDownloadEntry) totalPages() int {
	if e.PageSize <= 0 {
		return 0
	}
	return (len(e.MessageQueue) + e.PageSize - 1) / e.PageSize
}

// isCompleted reports whether the entry has finished the ACK protocol (tombstone state).
// isCompleted 判断条目是否已收齐全部页 ACK（进入短期完成墓碑态）。
func (e *syncDownloadEntry) isCompleted() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return !e.completedAt.IsZero()
}

// connClosed reports whether the bound connection close signal is already closed.
// connClosed 判断绑定的连接关闭信号是否已关闭；nil 视为未知（未关闭）。
func connClosed(done <-chan struct{}) bool {
	if done == nil {
		return false
	}
	select {
	case <-done:
		return true
	default:
		return false
	}
}

// noteContentFillPool 是用于分页发送前按需回填笔记正文的小并发 worker pool，
// 并发度限制在个位数，避免大批量笔记回填时把磁盘 IO 打成突发洪峰。
var noteContentFillPool = workerpool.New(&workerpool.Config{MaxWorkers: 6, QueueSize: 256}, nil)

var syncDownloadCacheMap sync.Map

const (
	syncDownloadCacheTTL     = 10 * time.Minute
	syncDownloadCacheMaxIdle = 24 * time.Hour
	syncDownloadCompletedTTL = 60 * time.Second
)

func init() {
	go func() {
		for {
			time.Sleep(1 * time.Minute)
			evictExpiredSyncDownloads(time.Now())
		}
	}()
}

// connDone returns the close signal of the client's connection, or nil when unavailable.
// connDone 返回客户端连接的关闭信号，不可用时返回 nil。
func connDone(c *pkgapp.WebsocketClient) <-chan struct{} {
	if c == nil || c.WsCtx == nil {
		return nil
	}
	return c.WsCtx.Done()
}

// syncDownloadExpired reports whether an entry may be evicted at now.
// 规则：
//   - 已完成墓碑：超过 60s 或连接已关闭即回收；
//   - 活跃条目：连接存活期间不因 10m 空闲 TTL 驱逐，但超过 24h maxIdle 兜底回收；
//   - 连接已关闭立即回收；无连接信号（nil）沿用 10m 空闲 TTL。
func syncDownloadExpired(e *syncDownloadEntry, now time.Time) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	if !e.completedAt.IsZero() {
		return now.Sub(e.completedAt) > syncDownloadCompletedTTL || connClosed(e.ConnDone)
	}
	// 连接已关闭时立即视为过期（含旧插件不确认末页、条目仍停留在活跃态的未确认队列），
	// 不再被下面 idle<=10m 的活跃期早退挡住，保证断连后下一次扫描就能释放。
	if connClosed(e.ConnDone) {
		return true
	}
	idle := now.Sub(e.UpdatedAt)
	if idle > syncDownloadCacheMaxIdle {
		return true
	}
	if idle <= syncDownloadCacheTTL {
		return false
	}
	if e.ConnDone == nil {
		return true
	}
	return false
}

func evictExpiredSyncDownloads(now time.Time) {
	syncDownloadCacheMap.Range(func(k, v interface{}) bool {
		if syncDownloadExpired(v.(*syncDownloadEntry), now) {
			// 仅当该键仍指向本次检查的条目时才删除，避免误删并发覆盖的同键新条目。
			syncDownloadCacheMap.CompareAndDelete(k, v)
		}
		return true
	})
}

func syncDownloadKey(uid int64, context, typeName string) string {
	return fmt.Sprintf("%d_%s_%s", uid, context, typeName)
}

func syncDownloadGet(uid int64, context, typeName string) (*syncDownloadEntry, bool) {
	key := syncDownloadKey(uid, context, typeName)
	val, ok := syncDownloadCacheMap.Load(key)
	if !ok {
		return nil, false
	}
	entry := val.(*syncDownloadEntry)
	// 连接已关闭的条目（含未确认末页的活跃条目与完成墓碑）立即释放，不等下一轮清理扫描；
	// CompareAndDelete 保证不误删同键上后来覆盖的新条目。
	entry.mu.Lock()
	done := entry.ConnDone
	entry.mu.Unlock()
	if connClosed(done) {
		syncDownloadCacheMap.CompareAndDelete(key, val)
		return nil, false
	}
	return entry, true
}

func syncDownloadStore(uid int64, context, typeName string, entry *syncDownloadEntry) {
	key := syncDownloadKey(uid, context, typeName)
	entry.mu.Lock()
	entry.UID = uid
	entry.UpdatedAt = time.Now()
	entry.mu.Unlock()
	syncDownloadCacheMap.Store(key, entry)
	// 连接在登记前已关闭：条目不会再被任何 ACK 使用，立即释放。
	if connClosed(entry.ConnDone) {
		syncDownloadCacheMap.CompareAndDelete(key, entry)
	}
}

func syncDownloadDelete(uid int64, context, typeName string) {
	key := syncDownloadKey(uid, context, typeName)
	syncDownloadCacheMap.Delete(key)
}

// syncDownloadDropStale 在同一连接发起同一类型的新一轮同步时，删除该连接该类型其他 context 的
// 旧下行条目：新一轮已取代旧轮，旧条目的后续页不会再被 ACK，只会驻留到连接关闭或 24h 上限。
// 连接身份按 ConnDone（连接的 WsCtx.Done()）比较，并按 uid 隔离；done 为 nil 时无法识别连接，不做清理。
func syncDownloadDropStale(uid int64, done <-chan struct{}, typeName, context string) {
	if done == nil {
		return
	}
	syncDownloadCacheMap.Range(func(k, v interface{}) bool {
		e := v.(*syncDownloadEntry)
		e.mu.Lock()
		match := e.UID == uid && e.ConnDone == done && e.TypeName == typeName && e.Context != context
		e.mu.Unlock()
		if match {
			syncDownloadCacheMap.CompareAndDelete(k, v)
		}
		return true
	})
}

// pageActionForType maps a sync type name to its page control action.
func pageActionForType(typeName string) (WebSocketSendAction, bool) {
	switch typeName {
	case "note":
		return NoteSyncPage, true
	case "file":
		return FileSyncPage, true
	case "setting":
		return SettingSyncPage, true
	case "folder":
		return FolderSyncPage, true
	default:
		return "", false
	}
}

// sendTerminalSyncPage sends an empty terminal sync page (TotalCount=0, IsLast=true)
// carrying vault and context so clients stop retrying ACKs cleanly.
func sendTerminalSyncPage(c *pkgapp.WebsocketClient, typeName, vault, msgCtx string, pageIndex, pageSize int) {
	if c == nil {
		return
	}
	pageAction, ok := pageActionForType(typeName)
	if !ok {
		return
	}
	if pageIndex < 0 {
		pageIndex = 0
	}
	if pageSize <= 0 {
		pageSize = 50
	}
	resp := code.Success.WithData(dto.SyncPageMessage{
		PageIndex:  pageIndex,
		PageSize:   pageSize,
		TotalCount: 0,
		IsLast:     true,
	})
	if c.ProtoVersion >= 2 {
		resp = envelopePageIndex(resp, pageIndex)
	}
	resp = resp.WithVault(vault).WithContext(msgCtx)
	c.ToResponse(resp, string(pageAction))
}

// sendTerminalSyncPageFunc is a test seam over sendTerminalSyncPage. Production code never reassigns it.
var sendTerminalSyncPageFunc = sendTerminalSyncPage

// pump 推进下行窗口（同步流水线设计 §4.2）：在窗口允许的范围内尽量多发送尚未发出的页。
// Window=0（stop-and-wait）时 max(Window,1)=1，循环每次调用最多发一页，与 3.5.x 前逐页行为
// 逐消息等价。末页发送后不再立即销毁条目：原插件对 isLast 不发 ACK，末页若丢失需要保留队列
// 以响应重复 ACK 重发末页；只有全部页（含末页）都收到 ACK 后才进入 60s 完成墓碑态。
// 调用前必须持有 entry.mu。
func pump(c *pkgapp.WebsocketClient, entry *syncDownloadEntry) {
	window := entry.Window
	if window < 1 {
		window = 1
	}
	total := entry.totalPages()
	for entry.SentPage < total && entry.SentPage < entry.AckedPage+window {
		if !sendSyncPageFunc(c, entry) {
			return // 当前页未能完整准备，不推进发送水位。
		}
		entry.SentPage++
		entry.UpdatedAt = time.Now()
	}
	// 全 ACK 后才完成：必须收到末页 ACK（AckedPage >= total），此时所有页均已确认。
	// 原插件对 isLast 不发 ACK，因此该类条目会保持活跃，直到同连接新一轮/断连/24h 兜底回收，
	// 期间重复 ACK 仍可重发末页，避免末页丢失时无法恢复。
	if total > 0 && entry.SentPage >= total && entry.AckedPage >= total {
		entry.completedAt = time.Now()
		entry.MessageQueue = nil
		entry.FillContent = nil
	}
}

// sendSyncPageFunc is a seam over sendSyncPage: pump() calls through this package-level var
// instead of the function directly, so tests can swap in a fake that records SentPage
// without needing a live WebsocketClient/gws.Conn to actually write frames to.
var sendSyncPageFunc = sendSyncPage

// envelopePageIndex 把内部 0-based 页码映射为信封线上值：线上值 = 内部页码 + 1（1-based）。
// 原因：WSResponse.pageIndex 是 proto3 非 optional int32，第 0 页若按 0-based 上线，pb 编码下
// 零值不落线，客户端解码得 0——与非分页消息（同样解码得 0）无法区分，C3 的
// 「pageIndex === undefined → 退回旧路径」选路会把第 0 页误判为非分页消息。改为 1-based 后：
// 线上值 0/缺省 = 非分页消息，线上值 n>0 = 内部第 n-1 页。仅信封线上值做此偏移，服务端内部
// SentPage/AckedPage 以及客户端→服务端的 PageAck.pageIndex 请求字段全部保持 0-based 不变。
func envelopePageIndex(c2 *code.Code, page int) *code.Code {
	return c2.WithPageIndex(page + 1)
}

// sendSyncPage 发送 entry.SentPage 指向的页（页元数据 + 该页全部明细），返回是否已发出该页。
// 不负责推进 SentPage、不负责判断是否销毁 entry —— 这两件事由调用方 pump 统一处理，
// 使"发送"与"窗口推进"职责分离。调用前必须持有 entry.mu（由 pump 的调用者持有）。
func sendSyncPage(c *pkgapp.WebsocketClient, entry *syncDownloadEntry) bool {
	page := entry.SentPage
	start := page * entry.PageSize
	end := start + entry.PageSize
	if end > len(entry.MessageQueue) {
		end = len(entry.MessageQueue)
	}

	chunk := entry.MessageQueue[start:end]
	pageAction, ok := pageActionForType(entry.TypeName)
	if !ok {
		return false
	}
	if entry.FillContent != nil {
		chunk, ok = fillSyncNotePage(c.Context(), chunk, entry.FillContent)
		if !ok {
			// 旧 CLI 按动作名确认分页，错误不能用成功页的动作名。
			c.ToResponse(code.ErrorNoteGetFailed.WithVault(entry.Vault).WithContext(entry.Context), pageAction+"Ack")
			return false
		}
	}

	// 明细信封 pageIndex（§2.4）：仅 pv>=2 连接填写，旧连接维持零值/缺省
	withPageIndex := func(c2 *code.Code) *code.Code {
		if c.ProtoVersion >= 2 {
			return envelopePageIndex(c2, page)
		}
		return c2
	}

	// 1. 发送 Page 页面控制指示元数据 (不含消息体，仅作元数据声明)
	c.ToResponse(withPageIndex(code.Success.WithData(dto.SyncPageMessage{
		PageIndex:  page,
		PageSize:   entry.PageSize,
		TotalCount: len(chunk),
		IsLast:     end == len(entry.MessageQueue),
	})).WithVault(entry.Vault).WithContext(entry.Context), string(pageAction))

	// 2. 紧接着逐个发送本页的所有明细消息
	for _, msg := range chunk {
		c.ToResponse(withPageIndex(code.Success.WithData(msg.Data)).WithVault(entry.Vault).WithContext(msg.Context), msg.Action)
	}

	return true
}

// 缓存缺失不等于传输完成。只有明确完成的条目才能回复空终页，否则客户端会把未收齐的下载记为完成。
func handleSyncDownloadAck(c *pkgapp.WebsocketClient, params *dto.SyncPageAckRequest, kind string, log *zap.Logger) {
	entry, ok := syncDownloadGet(c.User.UID, params.Context, kind)
	if !ok || entry.Vault != params.Vault || (entry.ConnDone != nil && entry.ConnDone != connDone(c)) {
		log.Warn("SyncPageAck: download unavailable", zap.String(logger.FieldTraceID, c.TraceID), zap.String("type", kind))
		action, _ := pageActionForType(kind)
		c.ToResponse(code.ErrorInvalidParams.WithDetails("sync download unavailable").WithVault(params.Vault).WithContext(params.Context), action+"Ack")
		return
	}
	handlePageAck(c, entry, params.PageIndex, kind, log, c.TraceID)
}

// handlePageAck 实现四处 XxxSyncPageAck handler 共用的 §4.2 分支表。
// 调用前 entry 必须已通过 syncDownloadGet 找到；本函数内部获取并释放 entry.mu。
func handlePageAck(c *pkgapp.WebsocketClient, entry *syncDownloadEntry, pageIndex int, typeName string, log *zap.Logger, traceID string) {
	entry.mu.Lock()
	defer entry.mu.Unlock()

	if !entry.completedAt.IsZero() {
		// 已收齐全部页 ACK 的短时墓碑：对迟到/重复 ACK 幂等回空终页，避免客户端 15s 重试死循环。
		log.Debug("SyncPageAck: entry already completed (tombstone), replying with terminal page",
			zap.String(logger.FieldTraceID, traceID),
			zap.String("type", typeName),
			zap.String("context", entry.Context),
			zap.Int("got", pageIndex))
		nextPage := pageIndex + 1
		if nextPage < 0 {
			nextPage = 0
		}
		sendTerminalSyncPageFunc(c, entry.TypeName, entry.Vault, entry.Context, nextPage, entry.PageSize)
		return
	}

	if pageIndex == -1 {
		// 首拉或首拉重传：同时重置 AckedPage=0 和 SentPage=0 再 pump()，彻底修复首拉重传死锁（#498）。
		entry.AckedPage = 0
		entry.SentPage = 0
		entry.UpdatedAt = time.Now()
		pump(c, entry)
		return
	}

	switch {
	case pageIndex < entry.AckedPage-1:
		// 过期重复 ack：忽略
		log.Debug("SyncPageAck: expired duplicate ack, ignoring",
			zap.String(logger.FieldTraceID, traceID),
			zap.String("type", typeName),
			zap.String("context", entry.Context),
			zap.Int("ackedPage", entry.AckedPage),
			zap.Int("got", pageIndex))
	case pageIndex == entry.AckedPage-1:
		// 客户端重发了上一 ack，说明它没收到后续页（含未 ACK 的末页）：回退 SentPage=AckedPage，重发窗口
		log.Warn("SyncPageAck: received retransmitted ack for previous page, rewinding window and resending",
			zap.String(logger.FieldTraceID, traceID),
			zap.String("type", typeName),
			zap.String("context", entry.Context),
			zap.Int("ackedPage", entry.AckedPage),
			zap.Int("sentPage", entry.SentPage),
			zap.Int("got", pageIndex))
		entry.SentPage = entry.AckedPage
		entry.UpdatedAt = time.Now()
		pump(c, entry)
	case pageIndex < entry.SentPage:
		// AckedPage-1 < pageIndex < SentPage：正常推进水位（允许乱序 ack，取最高水位）
		entry.AckedPage = pageIndex + 1
		entry.UpdatedAt = time.Now()
		pump(c, entry)
	default:
		// pageIndex >= SentPage：客户端 ack 了一个从未发过的页，异常，仅告警不处理
		log.Warn("SyncPageAck: client acked a page never sent, ignoring",
			zap.String(logger.FieldTraceID, traceID),
			zap.String("type", typeName),
			zap.String("context", entry.Context),
			zap.Int("sentPage", entry.SentPage),
			zap.Int("got", pageIndex))
	}
}
