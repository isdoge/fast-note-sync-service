package api_router

import (
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/haierkeys/fast-note-sync-service/internal/app"
	"github.com/haierkeys/fast-note-sync-service/internal/dto"
	pkgapp "github.com/haierkeys/fast-note-sync-service/pkg/app"
	"github.com/haierkeys/fast-note-sync-service/pkg/code"
	apperrors "github.com/haierkeys/fast-note-sync-service/pkg/errors"
	"go.uber.org/zap"
)

// NativeDirectoryHandler serves the built-in native-directory admin API and the
// CLI-facing mirror of it. Every endpoint requires the effective administrator.
// NativeDirectoryHandler 提供内置本地目录管理 API 及其 CLI 镜像接口；每个端点都
// 要求生效管理员身份。
type NativeDirectoryHandler struct {
	Handler
	clientsProvider func() []pkgapp.WSClientInfo
}

// NewNativeDirectoryHandler creates the handler.
// NewNativeDirectoryHandler 创建处理器。
func NewNativeDirectoryHandler(a *app.App, wss *pkgapp.WebsocketServer) *NativeDirectoryHandler {
	return &NativeDirectoryHandler{Handler: Handler{App: a, WSS: wss}}
}

func (h *NativeDirectoryHandler) requireAdmin(c *gin.Context) bool {
	uid := pkgapp.GetUID(c)
	if uid == 0 {
		pkgapp.NewResponse(c).ToResponse(code.ErrorNotUserAuthToken)
		return false
	}
	if !requireEffectiveAdmin(c.Request.Context(), h.App, uid) {
		pkgapp.NewResponse(c).ToResponse(code.ErrorUserIsNotAdmin)
		return false
	}
	return true
}

func parseUintParam(c *gin.Context, name string) (uint64, bool) {
	raw := c.Param(name)
	value, err := strconv.ParseUint(raw, 10, 64)
	if err != nil || value == 0 {
		pkgapp.NewResponse(c).ToResponse(code.ErrorInvalidParams.WithDetails(name + " must be a positive integer"))
		return 0, false
	}
	return value, true
}

// Overview returns the global switch, allowed roots and all mappings.
// Overview 返回全局开关、允许根与全部映射。
func (h *NativeDirectoryHandler) Overview(c *gin.Context) {
	if !h.requireAdmin(c) {
		return
	}
	data, err := h.App.NativeDirectoryService.Overview(c.Request.Context())
	if err != nil {
		apperrors.ErrorResponse(c, err)
		return
	}
	pkgapp.NewResponse(c).ToResponse(code.Success.WithData(data))
}

// Vaults lists the vaults of the selected user for the mapping form. It is
// deliberately separate from /api/vault: that endpoint is bound to the caller's
// own UID and must not be widened for administrators.
// Vaults 为映射表单列出所选用户的笔记库。它刻意独立于 /api/vault：后者固定
// 使用调用者自己的 UID，不能为管理员放宽。
func (h *NativeDirectoryHandler) Vaults(c *gin.Context) {
	if !h.requireAdmin(c) {
		return
	}
	raw := strings.TrimSpace(c.Query("uid"))
	uid, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || uid <= 0 {
		pkgapp.NewResponse(c).ToResponse(code.ErrorInvalidParams.WithDetails("uid must be a positive integer"))
		return
	}
	data, err := h.App.VaultService.List(c.Request.Context(), uid)
	if err != nil {
		apperrors.ErrorResponse(c, err)
		return
	}
	if data == nil {
		data = make([]*dto.VaultDTO, 0)
	}
	pkgapp.NewResponse(c).ToResponse(code.Success.WithData(data))
}

func isLegacyCLIClient(clientType, clientName string) bool {
	combined := strings.ToLower(strings.TrimSpace(clientType) + " " + strings.TrimSpace(clientName))
	return strings.Contains(combined, "fns-cli") ||
		strings.Contains(combined, "fastnodesync") ||
		strings.Contains(combined, "fast-note-sync-cli")
}

// MigrationCheck reports online legacy CLI connections and candidate directories
// under allowed-roots containing .fns_state.json for the WebGUI migration wizard.
// MigrationCheck 返回当前在线的旧版 CLI 客户端连接及 allowed-roots 下包含
// .fns_state.json 的候选迁移目录，供 WebGUI 迁移向导使用。
func (h *NativeDirectoryHandler) MigrationCheck(c *gin.Context) {
	if !h.requireAdmin(c) {
		return
	}

	candidates := make([]*dto.NativeDirectoryLegacyCandidate, 0)
	var scanTruncated bool
	if h.App.NativeDirectoryService != nil {
		detected, truncated, err := h.App.NativeDirectoryService.DetectLegacyCandidates(c.Request.Context())
		if err != nil {
			apperrors.ErrorResponse(c, err)
			return
		}
		if detected != nil {
			candidates = detected
		}
		scanTruncated = truncated
	}

	var wsClients []pkgapp.WSClientInfo
	if h.clientsProvider != nil {
		wsClients = h.clientsProvider()
	} else if h.WSS != nil {
		wsClients = h.WSS.GetClients()
	}

	legacyClients := make([]*dto.NativeDirectoryLegacyClient, 0)
	for _, cl := range wsClients {
		if !isLegacyCLIClient(cl.ClientType, cl.ClientName) {
			continue
		}
		legacyClients = append(legacyClients, &dto.NativeDirectoryLegacyClient{
			UID:           cl.UID,
			ClientName:    cl.ClientName,
			ClientType:    cl.ClientType,
			ClientVersion: cl.ClientVersion,
			RemoteAddr:    cl.RemoteAddr,
			TokenID:       cl.TokenID,
			StartTime:     cl.StartTime.String(),
		})
	}

	pkgapp.NewResponse(c).ToResponse(code.Success.WithData(&dto.NativeDirectoryMigrationCheck{
		OnlineLegacyClients: legacyClients,
		Candidates:          candidates,
		ScanTruncated:       scanTruncated,
	}))
}

// UpdateSettings toggles the global runtime switch and persists it.
// UpdateSettings 切换并持久化全局运行时开关。
func (h *NativeDirectoryHandler) UpdateSettings(c *gin.Context) {
	if !h.requireAdmin(c) {
		return
	}
	params := &dto.NativeDirectorySettingsRequest{}
	if ok, errs := pkgapp.BindAndValid(c, params); !ok {
		pkgapp.NewResponse(c).ToResponse(code.ErrorInvalidParams.WithDetails(errs.ErrorsToString()))
		return
	}
	data, err := h.App.NativeDirectoryService.SetGlobalEnabled(c.Request.Context(), params.Enabled)
	if err != nil {
		apperrors.ErrorResponse(c, err)
		return
	}
	pkgapp.NewResponse(c).ToResponse(code.Success.WithData(data))
}

// Get returns one mapping with live counters.
// Get 返回单条映射及实时计数。
func (h *NativeDirectoryHandler) Get(c *gin.Context) {
	if !h.requireAdmin(c) {
		return
	}
	id, ok := parseUintParam(c, "id")
	if !ok {
		return
	}
	data, err := h.App.NativeDirectoryService.GetMapping(c.Request.Context(), id)
	if err != nil {
		apperrors.ErrorResponse(c, err)
		return
	}
	pkgapp.NewResponse(c).ToResponse(code.Success.WithData(data))
}

// Create registers a mapping. It never scans or writes the target directory.
// Create 登记一条映射；不扫描、不写入目标目录。
func (h *NativeDirectoryHandler) Create(c *gin.Context) {
	if !h.requireAdmin(c) {
		return
	}
	params := &dto.NativeDirectoryMappingRequest{}
	if ok, errs := pkgapp.BindAndValid(c, params); !ok {
		pkgapp.NewResponse(c).ToResponse(code.ErrorInvalidParams.WithDetails(errs.ErrorsToString()))
		return
	}
	data, err := h.App.NativeDirectoryService.CreateMapping(c.Request.Context(), params)
	if err != nil {
		apperrors.ErrorResponse(c, err)
		return
	}
	pkgapp.NewResponse(c).ToResponse(code.SuccessCreate.WithData(data))
}

// Update edits a mapping. Changing the target is refused once baselines exist.
// Update 修改映射；已有基线的映射不允许更改目标。
func (h *NativeDirectoryHandler) Update(c *gin.Context) {
	if !h.requireAdmin(c) {
		return
	}
	id, ok := parseUintParam(c, "id")
	if !ok {
		return
	}
	params := &dto.NativeDirectoryMappingRequest{}
	if ok, errs := pkgapp.BindAndValid(c, params); !ok {
		pkgapp.NewResponse(c).ToResponse(code.ErrorInvalidParams.WithDetails(errs.ErrorsToString()))
		return
	}
	data, err := h.App.NativeDirectoryService.UpdateMapping(c.Request.Context(), id, params)
	if err != nil {
		apperrors.ErrorResponse(c, err)
		return
	}
	pkgapp.NewResponse(c).ToResponse(code.SuccessUpdate.WithData(data))
}

// Delete removes the registration and its state. Ordinary files stay untouched.
// Delete 删除登记及其状态；目录中的普通文件原样保留。
func (h *NativeDirectoryHandler) Delete(c *gin.Context) {
	if !h.requireAdmin(c) {
		return
	}
	id, ok := parseUintParam(c, "id")
	if !ok {
		return
	}
	if err := h.App.NativeDirectoryService.DeleteMapping(c.Request.Context(), id); err != nil {
		apperrors.ErrorResponse(c, err)
		return
	}
	pkgapp.NewResponse(c).ToResponse(code.SuccessDelete)
}

// Action runs one mapping action (scan/adopt/enable/disable/rescan/pause/resume).
// Action 执行一个映射操作（scan/adopt/enable/disable/rescan/pause/resume）。
func (h *NativeDirectoryHandler) Action(c *gin.Context) {
	if !h.requireAdmin(c) {
		return
	}
	id, ok := parseUintParam(c, "id")
	if !ok {
		return
	}
	params := &dto.NativeDirectoryActionRequest{}
	if ok, errs := pkgapp.BindAndValid(c, params); !ok {
		pkgapp.NewResponse(c).ToResponse(code.ErrorInvalidParams.WithDetails(errs.ErrorsToString()))
		return
	}
	data, err := h.App.NativeDirectoryService.Action(c.Request.Context(), id, params.Action)
	if err != nil {
		apperrors.ErrorResponse(c, err)
		return
	}
	pkgapp.NewResponse(c).ToResponse(code.Success.WithData(data))
}

// Conflicts lists recorded conflicts for one mapping.
// Conflicts 列出某映射的冲突记录。
func (h *NativeDirectoryHandler) Conflicts(c *gin.Context) {
	if !h.requireAdmin(c) {
		return
	}
	id, ok := parseUintParam(c, "id")
	if !ok {
		return
	}
	data, err := h.App.NativeDirectoryService.Conflicts(c.Request.Context(), id)
	if err != nil {
		apperrors.ErrorResponse(c, err)
		return
	}
	if data == nil {
		data = make([]*dto.NativeDirectoryConflictView, 0)
	}
	pkgapp.NewResponse(c).ToResponse(code.Success.WithData(data))
}

// ResolveConflict applies keep_server/keep_local/keep_both/skip to one conflict.
// ResolveConflict 对一条冲突应用 keep_server/keep_local/keep_both/skip。
func (h *NativeDirectoryHandler) ResolveConflict(c *gin.Context) {
	if !h.requireAdmin(c) {
		return
	}
	id, ok := parseUintParam(c, "id")
	if !ok {
		return
	}
	conflictID, ok := parseUintParam(c, "conflictId")
	if !ok {
		return
	}
	params := &dto.NativeDirectoryConflictActionRequest{}
	if ok, errs := pkgapp.BindAndValid(c, params); !ok {
		pkgapp.NewResponse(c).ToResponse(code.ErrorInvalidParams.WithDetails(errs.ErrorsToString()))
		return
	}
	data, err := h.App.NativeDirectoryService.ResolveConflict(c.Request.Context(), id, conflictID, params.Action)
	if err != nil {
		h.App.Logger().Warn("native directory: resolve conflict failed", zap.Uint64("mappingId", id), zap.Uint64("conflictId", conflictID), zap.Error(err))
		apperrors.ErrorResponse(c, err)
		return
	}
	pkgapp.NewResponse(c).ToResponse(code.SuccessUpdate.WithData(data))
}
