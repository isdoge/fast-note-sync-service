package api_router

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/haierkeys/fast-note-sync-service/internal/app"
	"github.com/haierkeys/fast-note-sync-service/internal/domain"
	"github.com/haierkeys/fast-note-sync-service/internal/dto"
	"github.com/haierkeys/fast-note-sync-service/internal/middleware"
	"github.com/haierkeys/fast-note-sync-service/internal/service"
	pkgapp "github.com/haierkeys/fast-note-sync-service/pkg/app"
	"github.com/haierkeys/fast-note-sync-service/pkg/code"
	apperrors "github.com/haierkeys/fast-note-sync-service/pkg/errors"
	"github.com/haierkeys/fast-note-sync-service/pkg/timex"
	"github.com/haierkeys/fast-note-sync-service/pkg/util"
	"go.uber.org/zap"
)

// FileHandler file API router handler
// FileHandler 文件 API 路由处理器
type FileHandler struct {
	*Handler
}

// NewFileHandler creates FileHandler instance
// NewFileHandler 创建 FileHandler 实例
func NewFileHandler(a *app.App, wss *pkgapp.WebsocketServer) *FileHandler {
	return &FileHandler{
		Handler: NewHandlerWithWSS(a, wss),
	}
}

// List retrieves file list
// @Summary Get file list
// @Description Get attachment list for current user with pagination, search, filter, and sort support
// @Tags File
// @Security UserAuthToken
// @Produce json
// @Param params query dto.FileListRequest true "Query Parameters"
// @Param pagination query pkgapp.PaginationRequest true "Pagination Parameters"
// @Success 200 {object} pkgapp.Res{data=pkgapp.ListRes{list=[]dto.FileDTO}} "Success"
// @Router /api/files [get]
func (h *FileHandler) List(c *gin.Context) {
	response := pkgapp.NewResponse(c)
	params := &dto.FileListRequest{}

	// Parameter binding and validation
	// 参数绑定和验证
	valid, errs := pkgapp.BindAndValid(c, params)
	if !valid {
		h.App.Logger().Error("FileHandler.List.BindAndValid errs", zap.Error(errs))
		response.ToResponse(code.ErrorInvalidParams.WithDetails(errs.ErrorsToString()).WithData(errs.MapsToString()))
		return
	}

	// Get UID
	// 获取用户 ID
	uid := pkgapp.GetUID(c)
	if uid == 0 {
		h.App.Logger().Error("FileHandler.List err uid=0")
		response.ToResponse(code.ErrorInvalidUserAuthToken)
		return
	}

	if c.Query("mirror") == "1" {
		bucketMask, filterBuckets, includeDeleted, err := parseMirrorQuery(c)
		if err != nil {
			response.ToResponse(code.ErrorInvalidParams.WithDetails(err.Error()))
			return
		}
		rows, err := h.App.GetFileService(h.getClientInfo(c)).ListByLastTime(c.Request.Context(), uid, &dto.FileSyncRequest{Vault: params.Vault, LastTime: mirrorInventoryLastTime})
		if err != nil {
			h.logError(c.Request.Context(), "FileHandler.List.Mirror", err)
			apperrors.ErrorResponse(c, err)
			return
		}
		items := make([]gin.H, 0, len(rows))
		for _, row := range rows {
			item, ok := mirrorFileItem(row)
			if !ok {
				h.logError(c.Request.Context(), "FileHandler.List.Mirror", errMirrorMissingRevision)
				response.ToResponse(code.ErrorFileListFailed.WithDetails(errMirrorMissingRevision.Error()))
				return
			}
			if !mirrorPathIncluded(row.Path, bucketMask, filterBuckets) {
				continue
			}
			if row.Action == "delete" && !includeDeleted {
				continue
			}
			items = append(items, item)
		}
		c.Header("Cache-Control", "no-store")
		response.ToResponse(code.Success.WithData(mirrorData(params.Vault, dto.SyncConflictKindFile, includeDeleted, items)))
		return
	}

	// Get request context
	// 获取请求上下文
	ctx := c.Request.Context()

	pager := pkgapp.NewPager(c)
	fileSvc := h.App.GetFileService(h.getClientInfo(c))
	files, count, err := fileSvc.List(ctx, uid, params, pager)
	if err != nil {
		h.logError(ctx, "FileHandler.List", err)
		apperrors.ErrorResponse(c, err)
		return
	}

	response.ToResponseList(code.Success, files, count)
}

// GetInfo retrieves raw content of file or note
// @Summary Get attachment content
// @Description Get raw binary data of an attachment by path, supports strong cache control
// @Tags File
// @Security UserAuthToken
// @Produce octet-stream
// @Param params query dto.FileGetRequest true "Get Parameters"
// @Success 200 {file} binary "Success"
// @Router /api/file [get]
func (h *FileHandler) GetInfo(c *gin.Context) {
	response := pkgapp.NewResponse(c)

	// 带 rangeRevision 的分片下载请求：整个应答一律 no-store，在入口统一设置，让后续每条出口
	// （参数校验失败、鉴权失败、一般错误、412、404、206/200、ServeContent 自己写的 416）都被覆盖，
	// 而不是在各分支逐处补。分片是短期中间数据，任何缓存长期保存某一版分片都可能与另一版拼接。
	// 看原始 query 而不是绑定结果：绑定失败时 params 可能未填充，但请求确实带了该参数。
	// A chunked-download request carrying rangeRevision answers no-store throughout. Set it once
	// up front so every exit below is covered (validation failure, auth failure, generic error,
	// 412, 404, 206/200, and the 416 ServeContent writes itself) instead of patching each branch.
	// Slices are short-lived: a cache that keeps one revision's slice could splice it with another.
	// Inspect the raw query, not the bound struct: on bind failure params may be unfilled though
	// the request did carry the parameter.
	if _, ok := c.GetQuery("rangeRevision"); ok {
		c.Header("Cache-Control", "no-store")
	}

	params := &dto.FileGetRequest{}

	// Parameter binding and validation
	valid, errs := pkgapp.BindAndValid(c, params)
	if !valid {
		h.App.Logger().Error("FileHandler.GetContent.BindAndValid err", zap.Error(errs))
		response.ToResponse(code.ErrorInvalidParams.WithDetails(errs.ErrorsToString()).WithData(errs.MapsToString()))
		return
	}

	// Get UID
	uid := pkgapp.GetUID(c)
	if uid == 0 {
		h.App.Logger().Error("FileHandler.GetContent err uid=0")
		response.ToResponse(code.ErrorInvalidUserAuthToken)
		return
	}

	// Calculate PathHash
	if params.PathHash == "" {
		params.PathHash = util.EncodeHash32(params.Path)
	}

	// Get request context
	ctx := c.Request.Context()

	fileSvc := h.App.GetFileService(h.getClientInfo(c))
	savePath, contentType, mtime, etag, fileName, revision, file, err := fileSvc.GetContentInfo(ctx, uid, params)
	if err != nil {
		if errors.Is(err, service.ErrRangeRevisionMismatch) {
			// 分片下载钉版本失败：文件在两次 Range 之间被改动。回 HTTP 412 让客户端整体重取。
			// Revision pin for chunked download failed: the file changed between two Range
			// requests. Answer HTTP 412 so the client refetches whole.
			c.AbortWithStatus(http.StatusPreconditionFailed)
			return
		}
		// 带 rangeRevision 时开文件发生在 service 锁内；开失败（磁盘文件丢失）与旧路径
		// Handler 自己 os.Open 失败同样回 404。
		// With rangeRevision the open happens inside the service lock; a failed open (file
		// missing on disk) maps to 404 exactly like the legacy path's own os.Open failure.
		if params.RangeRevision != "" && errors.Is(err, os.ErrNotExist) {
			h.logError(ctx, "FileHandler.GetContent.Open", err)
			c.AbortWithStatus(http.StatusNotFound)
			return
		}
		h.logError(ctx, "FileHandler.GetContent", err)
		response.ToResponse(code.Failed.WithDetails(err.Error()))
		return
	}

	// 带 rangeRevision 的请求：service 已在与写入路径同一把按路径互斥锁内完成查库、版本核对和
	// os.Open，返回的句柄就是查到版本那份 inode，这里不再自己打开。
	// With rangeRevision the service already loaded the row, checked the revision and called
	// os.Open inside the same per-path mutex the write path holds, so the returned handle is the
	// inode of the revision that was looked up; do not reopen it here.
	if params.RangeRevision != "" {
		etag = `"` + "fns-rev-" + revision + `"`
	} else {
		// 旧请求：service 不打开文件，这里按原行为自己打开。
		// Legacy request: the service does not open the file; open it here as before.
		// Open file for zero-copy serving
		file, err = os.Open(savePath)
		if err != nil {
			h.logError(ctx, "FileHandler.GetContent.Open", err)
			c.AbortWithStatus(http.StatusNotFound)
			return
		}
		// #342 S-22：该端点需要用户令牌鉴权，附件是私有资源，禁止 CDN/代理等共享缓存
		// 存储（否则令牌撤销后缓存期内仍可取回文件）。浏览器本地缓存保留一年——
		// Obsidian 的云预览依赖它。s-maxage 一并去掉：private 下它无意义。
		// #342 S-22: this endpoint requires an authenticated user token, attachments are
		// private resources; shared caches (CDN/proxies) must not store them (otherwise the
		// file stays retrievable within the cache window after token revocation). Keep a
		// year of browser-local caching — Obsidian's cloud preview relies on it.
		c.Header("Cache-Control", "private, max-age=31536000, must-revalidate")
	}
	defer file.Close()

	// 带 rangeRevision 的分片下载：强 ETag 固定为 "fns-rev-<revision>"（含双引号）。客户端后续
	// 分片带 If-Range 时，http.ServeContent 只在 ETag 严格相等时才返回 206，否则回落到 200
	// 全量——这样同长度但内容不同的改动不会被误判成同一版本而混片。旧请求不带该参数，沿用原 ETag。
	// Chunked download with rangeRevision: the strong ETag is pinned to "fns-rev-<revision>"
	// (quotes included). On later slices http.ServeContent answers 206 only while If-Range matches
	// it exactly, otherwise it falls back to a full 200 — so a same-length modification is never
	// mistaken for the same revision and spliced in. Legacy requests keep the original ETag.
	//
	// Set response headers
	// 设置响应头
	if contentType != "" {
		c.Header("Content-Type", contentType)
	}
	if etag != "" {
		c.Header("ETag", etag)
	}

	// 带 rangeRevision 时包一层 writer：ServeContent 对无法满足的 Range 走 serveError，会主动删掉
	// Cache-Control（Go 1.23 起默认行为，GODEBUG=httpservecontentkeepheaders 是进程级开关，不能
	// 为单个端点打开）。包装器在写出 416 时把入口设置的 no-store 补回去；其它状态码原样透传，
	// 206/200 路径不受影响。旧请求不包装，行为完全不变。
	// With rangeRevision, wrap the writer: ServeContent answers an unsatisfiable Range through
	// serveError, which deletes Cache-Control (the default since Go 1.23; the
	// httpservecontentkeepheaders GODEBUG is process-wide and must not be flipped for one
	// endpoint). The wrapper re-applies the no-store set at entry when a 416 is written; every
	// other status passes through, so 206/200 are unaffected. Legacy requests are not wrapped.
	w := http.ResponseWriter(c.Writer)
	if params.RangeRevision != "" {
		w = keepCacheControlWriter{ResponseWriter: c.Writer, cacheControl: c.Writer.Header().Get("Cache-Control")}
	}
	http.ServeContent(w, c.Request, fileName, time.UnixMilli(mtime), file)
}

// keepCacheControlWriter 在写出 416 时补回 Cache-Control。
// ServeContent 对无法满足的 Range 走 serveError：先 Del("Cache-Control")，再 WriteHeader(416)。
// 删除发生在 WriteHeader 之前，而 header 真正发出是在 WriteHeader 内部，所以在 WriteHeader
// 拦截 416 并重新 Set 即可让 no-store 随应答发出。其它状态码原样透传。
// keepCacheControlWriter restores Cache-Control when a 416 is written.
// ServeContent answers an unsatisfiable Range through serveError, which Del("Cache-Control")s
// first and then calls WriteHeader(416). Headers are actually sent inside WriteHeader, so
// re-setting Cache-Control on the way into a 416 makes no-store go out with the response.
// Every other status passes through untouched.
type keepCacheControlWriter struct {
	http.ResponseWriter
	cacheControl string
}

func (w keepCacheControlWriter) WriteHeader(code int) {
	if code == http.StatusRequestedRangeNotSatisfiable {
		w.ResponseWriter.Header().Set("Cache-Control", w.cacheControl)
	}
	w.ResponseWriter.WriteHeader(code)
}

// GetSharedContent retrieves shared file content
// @Summary Get shared attachment content
// @Description Get raw binary data of a specific attachment via share token
// @Tags File
// @Produce octet-stream
// @Success 200 {file} binary "Success"
// @Router /api/share/file [get]

// Delete deletes a file
// @Summary Delete attachment
// @Description Permanently delete a specific attachment record and its physical file. Sending both baseRevision and baseHash turns the delete into a conditional delete; a mismatch returns code 530 with a structured conflict body.
// @Tags File
// @Security UserAuthToken
// @Produce json
// @Param params query dto.FileDeleteRequest true "Delete Parameters"
// @Success 200 {object} pkgapp.Res{data=dto.FileDTO} "Success"
// @Router /api/file [delete]
func (h *FileHandler) Delete(c *gin.Context) {
	response := pkgapp.NewResponse(c)
	params := &dto.FileDeleteRequest{}

	// Parameter binding and validation
	// 参数绑定和验证
	valid, errs := pkgapp.BindAndValid(c, params)

	if !valid {
		h.App.Logger().Error("FileHandler.Delete.BindAndValid err", zap.Error(errs))
		response.ToResponse(code.ErrorInvalidParams.WithDetails(errs.ErrorsToString()).WithData(errs.MapsToString()))
		return
	}

	// Get UID
	// 获取用户 ID
	uid := pkgapp.GetUID(c)
	if uid == 0 {
		h.App.Logger().Error("FileHandler.Delete err uid=0")
		response.ToResponse(code.ErrorInvalidUserAuthToken)
		return
	}

	// Validate and clean the path (#342 S-8)
	// 校验并清洗路径（#342 S-8）
	cleaned, ok := cleanAPIPath(params.Path)
	if !ok {
		response.ToResponse(code.ErrorInvalidPath)
		return
	}
	if params.Path != cleaned {
		params.PathHash = util.EncodeHash32(cleaned)
	}
	params.Path = cleaned

	// Calculate PathHash
	// 计算 PathHash
	if params.PathHash == "" {
		params.PathHash = util.EncodeHash32(params.Path)
	}

	// Get request context
	// 获取请求上下文
	ctx := c.Request.Context()

	fileSvc := h.App.GetFileService(h.getClientInfo(c))

	// 调用方显式提供基线字段时启用条件删除；全部省略时 Baseline 保持 nil。
	// Only an explicit baseline switches to a conditional delete.
	params.Baseline = dto.BuildBaselineCommit(params.BaseHash, params.BaseHashMissing, params.BaseRevision, params.IsConflictResolved)

	// Execute deletion
	// 执行删除
	file, err := fileSvc.Delete(ctx, uid, params)
	if err != nil {
		if conflict, ok := baselineConflictOf(err); ok {
			h.respondBaselineConflict(c, uid, dto.SyncConflictKindFile, params.Vault, params.Path, params.PathHash, params.BaseHash, conflict)
			return
		}
		h.logError(ctx, "FileHandler.Delete", err)
		apperrors.ErrorResponse(c, err)
		return
	}

	response.ToResponse(code.Success.WithData(file))

	// 条件删除命中不存在/已删除的行时是幂等空操作：不广播。
	// A conditional delete that hit a missing/already-deleted row is an idempotent no-op.
	if params.Baseline != nil && file.Unchanged {
		return
	}

	h.WSS.BroadcastToUser(uid, code.Success.WithData(
		dto.FileSyncDeleteMessage{
			Path:     file.Path,
			PathHash: file.PathHash,
			Ctime:    file.Ctime,
			Mtime:    file.Mtime,
			Size:     file.Size,
		},
	).WithVault(params.Vault), "FileSyncDelete")
}

// Get retrieves file metadata
// @Summary Get attachment info
// @Description Get attachment metadata (FileDTO) by path
// @Tags File
// @Security UserAuthToken
// @Produce json
// @Param params query dto.FileGetRequest true "Get Parameters"
// @Success 200 {object} pkgapp.Res{data=dto.FileDTO} "Success"
// @Router /api/file/info [get]
func (h *FileHandler) Get(c *gin.Context) {
	response := pkgapp.NewResponse(c)
	params := &dto.FileGetRequest{}

	// Parameter binding and validation
	// 参数绑定和验证
	valid, errs := pkgapp.BindAndValid(c, params)
	if !valid {
		h.App.Logger().Error("FileHandler.Get.BindAndValid err", zap.Error(errs))
		response.ToResponse(code.ErrorInvalidParams.WithDetails(errs.ErrorsToString()).WithData(errs.MapsToString()))
		return
	}

	// Get UID
	// 获取用户 ID
	uid := pkgapp.GetUID(c)
	if uid == 0 {
		h.App.Logger().Error("FileHandler.Get err uid=0")
		response.ToResponse(code.ErrorInvalidUserAuthToken)
		return
	}

	// Calculate PathHash
	// 计算 PathHash
	if params.PathHash == "" {
		params.PathHash = util.EncodeHash32(params.Path)
	}

	// Get request context
	// 获取请求上下文
	ctx := c.Request.Context()

	fileSvc := h.App.GetFileService(h.getClientInfo(c))
	file, err := fileSvc.Get(ctx, uid, params)
	if err != nil {
		h.logError(ctx, "FileHandler.Get", err)
		response.ToResponse(code.Failed.WithDetails(err.Error()))
		return
	}

	if file == nil {
		response.ToResponse(code.ErrorNoteNotFound)
		return
	}

	// A soft-deleted row is "not on the server" unless the caller asks for the recycle bin:
	// the response carries no action field, so a tombstone would look like a live file whose
	// size/mtime/hash still match (clients use this to decide whether a local copy can go).
	// 未指定 isRecycle 时，软删除记录视为"服务端不存在"：响应里没有 action 字段，墓碑会被当成
	// 大小、时间、哈希都对得上的正常文件（客户端据此判断本地副本能否清理）。
	if !params.IsRecycle && file.Action == string(domain.FileActionDelete) {
		response.ToResponse(code.ErrorFileNotFound)
		return
	}

	response.ToResponse(code.Success.WithData(file))
}

// Restore restores a file from trash
// @Summary Restore attachment
// @Description Restore deleted attachment from trash
// @Tags File
// @Security UserAuthToken
// @Produce json
// @Param params body dto.FileRestoreRequest true "Restore Parameters"
// @Success 200 {object} pkgapp.Res{data=dto.FileDTO} "Success"
// @Router /api/file/restore [put]
func (h *FileHandler) Restore(c *gin.Context) {
	response := pkgapp.NewResponse(c)
	params := &dto.FileRestoreRequest{}

	// Parameter binding and validation
	// 参数绑定和验证
	valid, errs := pkgapp.BindAndValid(c, params)
	if !valid {
		h.App.Logger().Error("FileHandler.Restore.BindAndValid err", zap.Error(errs))
		response.ToResponse(code.ErrorInvalidParams.WithDetails(errs.ErrorsToString()).WithData(errs.MapsToString()))
		return
	}

	// Get UID
	// 获取用户 ID
	uid := pkgapp.GetUID(c)
	if uid == 0 {
		h.App.Logger().Error("FileHandler.Restore err uid=0")
		response.ToResponse(code.ErrorInvalidUserAuthToken)
		return
	}

	// Validate and clean the path (#342 S-8)
	// 校验并清洗路径（#342 S-8）
	cleaned, ok := cleanAPIPath(params.Path)
	if !ok {
		response.ToResponse(code.ErrorInvalidPath)
		return
	}
	if params.Path != cleaned {
		params.PathHash = util.EncodeHash32(cleaned)
	}
	params.Path = cleaned

	// Calculate PathHash
	// 计算 PathHash
	if params.PathHash == "" {
		params.PathHash = util.EncodeHash32(params.Path)
	}

	// Get request context
	// 获取请求上下文
	ctx := c.Request.Context()

	fileSvc := h.App.GetFileService(h.getClientInfo(c))

	// Execute restore
	// 执行恢复
	file, err := fileSvc.Restore(ctx, uid, params)
	if err != nil {
		h.logError(ctx, "FileHandler.Restore.FileRestore", err)
		apperrors.ErrorResponse(c, err)
		return
	}

	response.ToResponse(code.Success.WithData(file))
	h.WSS.BroadcastToUser(uid, code.Success.WithData(file).WithVault(params.Vault), "FileSyncUpdate")
}

// logError records error log, including Trace ID
// logError 记录错误日志，包含 Trace ID
func (h *FileHandler) logError(ctx context.Context, method string, err error) {
	traceID := middleware.GetTraceID(ctx)
	h.App.Logger().Error(method,
		zap.Error(err),
		zap.String("traceId", traceID),
	)
}

// RecycleClear clears files from recycle bin
// @Summary Clear recycle bin
// @Description Permanently clear selected files from recycle bin
// @Tags File
// @Security UserAuthToken
// @Accept json
// @Produce json
// @Param params body dto.FileRecycleClearRequest true "Clear Parameters"
// @Success 200 {object} pkgapp.Res "Success"
// @Router /api/file/recycle-clear [delete]
func (h *FileHandler) RecycleClear(c *gin.Context) {
	response := pkgapp.NewResponse(c)
	params := &dto.FileRecycleClearRequest{}

	if valid, errs := pkgapp.BindAndValid(c, params); !valid {
		h.App.Logger().Error("FileHandler.RecycleClear.BindAndValid err", zap.Error(errs))
		response.ToResponse(code.ErrorInvalidParams.WithDetails(errs.ErrorsToString()).WithData(errs.MapsToString()))
		return
	}

	uid := pkgapp.GetUID(c)
	if uid == 0 {
		h.App.Logger().Error("FileHandler.RecycleClear err uid=0")
		response.ToResponse(code.ErrorInvalidUserAuthToken)
		return
	}

	// Clearing the whole recycle bin (empty path and path hash) permanently
	// destroys every deleted attachment and requires the dedicated file_purge
	// capability. A single-path clear keeps file_w. The route-level check
	// accepts either capability because the body is not available there.
	// 整库清空回收站（路径与路径哈希均为空）会永久销毁全部已删除附件，需要
	// 专属 file_purge 能力；指定路径的清理仍为 file_w。路由层因拿不到请求体
	// 而接受任一能力。
	requiredFunction := "file_w"
	if params.Path == "" && params.PathHash == "" {
		requiredFunction = "file_purge"
	}
	if !middleware.RestFunctionAllowed(c, requiredFunction) {
		response.ToResponse(code.ErrorAuthTokenScopeRestricted.WithDetails("Permission denied: " + requiredFunction))
		return
	}

	// Validate and clean the path when targeting a single file (#342 S-8)
	// 指定单个文件时校验并清洗路径（#342 S-8）
	if params.Path != "" {
		cleaned, ok := cleanAPIPath(params.Path)
		if !ok {
			response.ToResponse(code.ErrorInvalidPath)
			return
		}
		if params.Path != cleaned {
			params.PathHash = util.EncodeHash32(cleaned)
		}
		params.Path = cleaned
	}

	ctx := c.Request.Context()
	fileSvc := h.App.GetFileService(h.getClientInfo(c))
	if err := fileSvc.RecycleClear(ctx, uid, params); err != nil {
		h.logError(ctx, "FileHandler.RecycleClear", err)
		apperrors.ErrorResponse(c, err)
		return
	}

	response.ToResponse(code.Success)
}

// Rename renames a file
// @Summary Rename attachment
// @Description Rename an attachment to a new path
// @Tags File
// @Security UserAuthToken
// @Accept json
// @Produce json
// @Param params body dto.FileRenameRequest true "Rename Parameters"
// @Success 200 {object} pkgapp.Res{data=dto.FileDTO} "Success"
// @Router /api/file/rename [post]
func (h *FileHandler) Rename(c *gin.Context) {
	response := pkgapp.NewResponse(c)
	params := &dto.FileRenameRequest{}

	// Parameter binding and validation
	// 参数绑定和验证
	valid, errs := pkgapp.BindAndValid(c, params)
	if !valid {
		h.App.Logger().Error("FileHandler.Rename.BindAndValid err", zap.Error(errs))
		response.ToResponse(code.ErrorInvalidParams.WithDetails(errs.ErrorsToString()).WithData(errs.MapsToString()))
		return
	}

	// Get UID
	// 获取用户 ID
	uid := pkgapp.GetUID(c)
	if uid == 0 {
		h.App.Logger().Error("FileHandler.Rename err uid=0")
		response.ToResponse(code.ErrorInvalidUserAuthToken)
		return
	}

	// Validate and clean both paths (#342 S-8)
	// 校验并清洗新旧两个路径（#342 S-8）
	newPath, codeErr := h.cleanWriteAPIPath(params.Path)
	oldPath, okOld := cleanAPIPath(params.OldPath)
	if codeErr != nil {
		response.ToResponse(codeErr)
		return
	}
	if !okOld {
		response.ToResponse(code.ErrorInvalidPath)
		return
	}
	if params.Path != newPath {
		params.PathHash = util.EncodeHash32(newPath)
	}
	params.Path = newPath
	if params.OldPath != oldPath {
		params.OldPathHash = util.EncodeHash32(oldPath)
	}
	params.OldPath = oldPath

	// Calculate PathHash
	if params.PathHash == "" {
		params.PathHash = util.EncodeHash32(params.Path)
	}
	if params.OldPathHash == "" {
		params.OldPathHash = util.EncodeHash32(params.OldPath)
	}

	// Get request context
	// 获取请求上下文
	ctx := c.Request.Context()

	fileSvc := h.App.GetFileService(h.getClientInfo(c))

	oldFile, newFile, err := fileSvc.Rename(ctx, uid, params)
	if err != nil {
		h.logError(ctx, "FileHandler.Rename", err)
		apperrors.ErrorResponse(c, err)
		return
	}

	response.ToResponse(code.Success.WithData(newFile))

	// Broadcast WebSocket event: FileSyncRename
	// 广播 WebSocket 事件: 文件同步重命名
	h.WSS.BroadcastToUser(uid, code.Success.WithData(dto.FileSyncRenameMessage{
		Path:             newFile.Path,
		PathHash:         newFile.PathHash,
		ContentHash:      newFile.ContentHash,
		Ctime:            newFile.Ctime,
		Mtime:            newFile.Mtime,
		Size:             newFile.Size,
		UpdatedTimestamp: newFile.UpdatedTimestamp,
		OldPath:          oldFile.Path,
		OldPathHash:      oldFile.PathHash,
	}).WithVault(params.Vault), "FileSyncRename")
}

// Upload uploads a file
// @Summary Upload attachment
// @Description Upload a file as an attachment. Sending any baseline field turns the upload into a conditional write; a mismatch returns code 530 with a structured conflict body and writes nothing.
// @Tags File
// @Security UserAuthToken
// @Accept multipart/form-data
// @Produce json
// @Param vault formData string true "Vault name"
// @Param path formData string true "File path"
// @Param pathHash formData string false "Path hash"
// @Param ctime formData int64 false "Creation timestamp"
// @Param mtime formData int64 false "Modification timestamp"
// @Param baseRevision formData string false "Server revision token of the baseline"
// @Param baseHash formData string false "Content hash baseline"
// @Param baseHashMissing formData boolean false "No trusted content baseline"
// @Param isConflictResolved formData boolean false "Marks a manual conflict resolution"
// @Param file formData file true "File to upload"
// @Success 200 {object} pkgapp.Res{data=dto.FileDTO} "Success"
// @Router /api/file [post]
func (h *FileHandler) Upload(c *gin.Context) {
	response := pkgapp.NewResponse(c)
	input := &dto.FileUploadRequest{}

	// Parameter binding and validation
	// 参数绑定和验证
	valid, errs := pkgapp.BindAndValid(c, input)
	if !valid {
		h.App.Logger().Error("FileHandler.Upload.BindAndValid err", zap.Error(errs))
		response.ToResponse(code.ErrorInvalidParams.WithDetails(errs.ErrorsToString()).WithData(errs.MapsToString()))
		return
	}

	// Get UID
	// 获取用户 ID
	uid := pkgapp.GetUID(c)
	if uid == 0 {
		h.App.Logger().Error("FileHandler.Upload err uid=0")
		response.ToResponse(code.ErrorInvalidUserAuthToken)
		return
	}

	// Validate and clean the path (#342 S-8)
	// 校验并清洗路径（#342 S-8）
	cleaned, codeErr := h.cleanWriteAPIPath(input.Path)
	if codeErr != nil {
		response.ToResponse(codeErr)
		return
	}
	if input.Path != cleaned {
		input.PathHash = util.EncodeHash32(cleaned)
	}
	input.Path = cleaned

	// Calculate PathHash
	if input.PathHash == "" {
		input.PathHash = util.EncodeHash32(input.Path)
	}

	// Get file from form
	file, err := c.FormFile("file")
	if err != nil {
		response.ToResponse(code.ErrorInvalidParams.WithDetails("file is required"))
		return
	}

	// Default timestamps if not provided
	// 部分第三方客户端传秒级时间戳，归一化为毫秒（#461）
	ctime := timex.NormalizeMilli(input.Ctime)
	mtime := timex.NormalizeMilli(input.Mtime)
	if ctime == 0 {
		ctime = time.Now().UnixMilli()
	}
	if mtime == 0 {
		mtime = time.Now().UnixMilli()
	}

	// Create temp path
	tempDir := h.App.Config().App.TempPath
	if tempDir == "" {
		tempDir = "storage/temp"
	}
	_ = os.MkdirAll(tempDir, 0755)
	tempPath := filepath.Join(tempDir, uuid.New().String())

	// Save uploaded file to temp path
	if err := c.SaveUploadedFile(file, tempPath); err != nil {
		h.logError(c.Request.Context(), "FileHandler.Upload.SaveUploadedFile", err)
		response.ToResponse(code.Failed.WithDetails("failed to save temp file"))
		return
	}
	defer os.Remove(tempPath) // Clean up temp file

	// Read file to calculate hash
	data, err := os.ReadFile(tempPath)
	if err != nil {
		h.logError(c.Request.Context(), "FileHandler.Upload.ReadFile", err)
		response.ToResponse(code.Failed.WithDetails("failed to read temp file"))
		return
	}

	// Map to internal Service DTO
	params := &dto.FileUpdateRequest{
		Vault:       input.Vault,
		Path:        input.Path,
		PathHash:    input.PathHash,
		ContentHash: util.EncodeHash32Bytes(data),
		SavePath:    tempPath,
		Size:        file.Size,
		Ctime:       ctime,
		Mtime:       mtime,
		// 显式基线字段启用条件写；全部省略时 Baseline 保持 nil，沿用旧行为。
		// Explicit baseline fields enable a conditional write; omitting all keeps nil.
		Baseline: dto.BuildBaselineCommit(input.BaseHash, input.BaseHashMissing, input.BaseRevision, input.IsConflictResolved),
	}

	ctx := c.Request.Context()
	fileSvc := h.App.GetFileService(h.getClientInfo(c))
	_, fileDTO, err := fileSvc.UpdateOrCreate(ctx, uid, params, false)
	if err != nil {
		if conflict, ok := baselineConflictOf(err); ok {
			h.respondBaselineConflict(c, uid, dto.SyncConflictKindFile, input.Vault, input.Path, input.PathHash, input.BaseHash, conflict)
			return
		}
		h.logError(ctx, "FileHandler.Upload.UpdateOrCreate", err)
		apperrors.ErrorResponse(c, err)
		return
	}

	response.ToResponse(code.Success.WithData(fileDTO))

	// Broadcast WebSocket event: FileSyncUpdate
	// 广播 WebSocket 事件: 文件同步更新
	h.WSS.BroadcastToUser(uid, code.Success.WithData(
		fileDTO.ToSyncModifyMessage(),
	).WithVault(input.Vault), "FileSyncUpdate")
}
