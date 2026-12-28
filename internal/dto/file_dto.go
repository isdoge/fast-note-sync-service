// Package dto Defines data transfer objects (request parameters and response structs)
// Package dto 定义数据传输对象（请求参数和响应结构体）
package dto

import "github.com/haierkeys/fast-note-sync-service/pkg/timex"

// FileUpdateCheckRequest Client request parameters for checking if updates are needed
// 客户端用于检查是否需要更新的请求参数
type FileUpdateCheckRequest struct {
	Vault              string `json:"vault" form:"vault" binding:"required" example:"MyVault"`                     // Vault name // 保险库名称
	Path               string `json:"path" form:"path" binding:"required" example:"Image.png"`                     // File path // 文件路径
	PathHash           string `json:"pathHash" form:"pathHash" binding:"required" example:"fhash123"`              // Path hash // 路径哈希
	ContentHash        string `json:"contentHash" form:"contentHash" binding:"" example:"chash456"`                // Content hash // 内容哈希
	Size               int64  `json:"size" form:"size" binding:"" example:"1024"`                                  // File size // 文件大小
	Ctime              int64  `json:"ctime" form:"ctime" binding:"required" example:"1700000000"`                  // Creation timestamp // 创建时间戳
	Mtime              int64  `json:"mtime" form:"mtime" binding:"required" example:"1700000000"`                  // Modification timestamp // 修改时间戳
	Context            string `json:"context" form:"context" example:"ctx123"`                                     // Context // 同步上下文
	BaseHash           string `json:"baseHash" form:"baseHash" example:"bhash789"`                                 // Content baseline // 内容基线
	BaseHashMissing    bool   `json:"baseHashMissing" form:"baseHashMissing" example:"false"`                      // No trusted content baseline // 没有可信内容基线
	BaseRevision       string `json:"baseRevision" form:"baseRevision" example:"0123456789abcdef0123456789abcdef"` // Server revision token of the baseline // 基线的服务端版本令牌
	IsConflictResolved bool   `json:"isConflictResolved" form:"isConflictResolved" example:"false"`                // Marks if conflict is resolved manually // 标记是否为手动解决冲突
	// Baseline is the conditional-commit contract, attached only by baseline-mode
	// WebSocket handlers; nil keeps the unconditional legacy write behavior.
	// Baseline 是条件提交契约，仅由基线模式 WebSocket 处理器附加；nil 保持旧的无条件写入。
	Baseline *BaselineCommit `json:"-" form:"-"`
}

// NormalizeSyncBaseline see dto.NormalizeBaseline.
// NormalizeSyncBaseline 见 dto.NormalizeBaseline。
func (r *FileUpdateCheckRequest) NormalizeSyncBaseline() {
	r.BaseHash, r.BaseHashMissing = NormalizeBaseline(r.BaseHash, r.BaseHashMissing)
}

// FileUploadRequest Request parameters for direct file upload (Internal/Public isolation)
// 用于直接文件上传的请求参数（实现内外隔离）
type FileUploadRequest struct {
	Vault    string `form:"vault" binding:"required" example:"MyVault"`  // Vault name // 保险库名称
	Path     string `form:"path" binding:"required" example:"Image.png"` // File path // 文件路径
	PathHash string `form:"pathHash" example:"fhash123"`                 // Path hash // 路径哈希
	Ctime    int64  `form:"ctime" example:"1700000000"`                  // Creation timestamp // 创建时间戳
	Mtime    int64  `form:"mtime" example:"1700000000"`                  // Modification timestamp // 修改时间戳
	// Conditional-write fields (optional; omit all of them for the legacy
	// unconditional upload).
	// 条件写字段（可选；全部省略即保持旧的无条件上传）。
	BaseHash           string `json:"baseHash" form:"baseHash" example:"bhash789"`                                 // Content baseline // 内容基线
	BaseHashMissing    bool   `json:"baseHashMissing" form:"baseHashMissing" example:"false"`                      // No trusted content baseline // 没有可信内容基线
	BaseRevision       string `json:"baseRevision" form:"baseRevision" example:"0123456789abcdef0123456789abcdef"` // Server revision token of the baseline // 基线的服务端版本令牌
	IsConflictResolved bool   `json:"isConflictResolved" form:"isConflictResolved" example:"false"`                // Marks if conflict is resolved manually // 标记是否为手动解决冲突
}

// FileUpdateRequest Request parameters for creating or modifying a file
// 用于创建或修改文件的请求参数
type FileUpdateRequest struct {
	Vault       string `json:"vault" form:"vault" binding:"required" example:"MyVault"`      // Vault name // 保险库名称
	Path        string `json:"path" form:"path" binding:"required" example:"Image.png"`      // File path // 文件路径
	PathHash    string `json:"pathHash" form:"pathHash" example:"fhash123"`                  // Path hash // 路径哈希
	ContentHash string `json:"contentHash" form:"contentHash" binding:"" example:"chash456"` // Content hash // 内容哈希
	SavePath    string `json:"-"`                                                            // Save path on server (Internal only) // 服务器保存路径（仅内部使用）
	Size        int64  `json:"size" form:"size" example:"1024"`                              // File size // 文件大小
	Ctime       int64  `json:"ctime" form:"ctime" example:"1700000000"`                      // Creation timestamp // 创建时间戳
	Mtime       int64  `json:"mtime" form:"mtime" example:"1700000000"`                      // Modification timestamp // 修改时间戳

	// Conditional-write fields, bound from JSON/form for REST and MCP callers that
	// want a guarded write; omitting all of them keeps the legacy behavior.
	// 条件写字段，供需要保护写入的 REST / MCP 调用方从 JSON / 表单绑定；全部省略保持旧行为。
	BaseHash           string `json:"baseHash" form:"baseHash" example:"bhash789"`                                 // Content baseline // 内容基线
	BaseHashMissing    bool   `json:"baseHashMissing" form:"baseHashMissing" example:"false"`                      // No trusted content baseline // 没有可信内容基线
	BaseRevision       string `json:"baseRevision" form:"baseRevision" example:"0123456789abcdef0123456789abcdef"` // Server revision token of the baseline // 基线的服务端版本令牌
	IsConflictResolved bool   `json:"isConflictResolved" form:"isConflictResolved" example:"false"`                // Marks if conflict is resolved manually // 标记是否为手动解决冲突

	// Baseline is the conditional-commit contract, attached by baseline-mode
	// WebSocket handlers and by REST/MCP callers that sent baseline fields; nil keeps
	// the unconditional legacy write behavior.
	// Baseline 是条件提交契约，由基线模式 WebSocket 处理器以及发送了基线字段的 REST/MCP
	// 调用方附加；nil 保持旧的无条件写入。
	Baseline *BaselineCommit `json:"-" form:"-"`
}

// FileDeleteRequest Parameters required for deleting a file
// 删除文件所需参数
type FileDeleteRequest struct {
	Vault              string `json:"vault" form:"vault" binding:"required" example:"MyVault"`                     // Vault name // 保险库名称
	Path               string `json:"path" form:"path" binding:"required" example:"Image.png"`                     // File path // 文件路径
	PathHash           string `json:"pathHash" form:"pathHash" binding:"required" example:"fhash123"`              // Path hash // 路径哈希
	Context            string `json:"context" form:"context" example:"ctx123"`                                     // Context // 同步上下文
	BaseHash           string `json:"baseHash" form:"baseHash" example:"bhash789"`                                 // Content baseline // 内容基线
	BaseHashMissing    bool   `json:"baseHashMissing" form:"baseHashMissing" example:"false"`                      // No trusted content baseline // 没有可信内容基线
	BaseRevision       string `json:"baseRevision" form:"baseRevision" example:"0123456789abcdef0123456789abcdef"` // Server revision token of the baseline // 基线的服务端版本令牌
	IsConflictResolved bool   `json:"isConflictResolved" form:"isConflictResolved" example:"false"`                // Marks if conflict is resolved manually // 标记是否为手动解决冲突

	// Baseline is the conditional-commit contract, attached by baseline-mode
	// WebSocket handlers and by REST/MCP callers that sent baseline fields; nil keeps
	// the unconditional legacy write behavior.
	// Baseline 是条件提交契约，由基线模式 WebSocket 处理器以及发送了基线字段的 REST/MCP
	// 调用方附加；nil 保持旧的无条件写入。
	Baseline *BaselineCommit `json:"-" form:"-"`
}

// NormalizeSyncBaseline see dto.NormalizeBaseline.
// NormalizeSyncBaseline 见 dto.NormalizeBaseline。
func (r *FileDeleteRequest) NormalizeSyncBaseline() {
	r.BaseHash, r.BaseHashMissing = NormalizeBaseline(r.BaseHash, r.BaseHashMissing)
}

// FileRestoreRequest parameters for restoring a file
// FileRestoreRequest 恢复文件请求参数
type FileRestoreRequest struct {
	Vault    string `json:"vault" form:"vault" binding:"required" example:"MyVault"` // Vault name // 保险库名称
	Path     string `json:"path" form:"path" binding:"required" example:"Image.png"` // File path // 文件路径
	PathHash string `json:"pathHash" form:"pathHash" example:"fhash123"`             // Path hash // 路径哈希
}

// FileRecycleClearRequest clean recycle bin request
// FileRecycleClearRequest 清理回收站请求
type FileRecycleClearRequest struct {
	Vault    string `json:"vault" form:"vault" binding:"required" example:"MyVault"` // Vault name // 保险库名称
	Path     string `json:"path" form:"path" example:"path/to/file.png"`             // File path, empty for all // 文件路径，为空则清理全部
	PathHash string `json:"pathHash" form:"pathHash" example:"fhash123"`             // Path hash // 路径哈希
}

// FileSyncCheckRequest/ Parameters for checking synchronization of a single record
// 同步检查单条记录的参数
type FileSyncCheckRequest struct {
	Path            string `json:"path" form:"path" example:"Image.png"`                                        // File path // 文件路径
	PathHash        string `json:"pathHash" form:"pathHash" binding:"required" example:"fhash123"`              // Path hash // 路径哈希
	ContentHash     string `json:"contentHash" form:"contentHash" binding:"" example:"chash456"`                // Content hash // 内容哈希
	Mtime           int64  `json:"mtime" form:"mtime" binding:"required" example:"1700000000"`                  // Modification timestamp // 修改时间戳
	Ctime           int64  `json:"ctime" form:"ctime" example:"1700000000"`                                     // Creation timestamp // 创建时间戳
	Size            int64  `json:"size" form:"size" example:"1024"`                                             // File size // 文件大小
	BaseHash        string `json:"baseHash" form:"baseHash" example:"bhash789"`                                 // Content baseline // 内容基线
	BaseHashMissing bool   `json:"baseHashMissing" form:"baseHashMissing" example:"false"`                      // No trusted content baseline // 没有可信内容基线
	BaseRevision    string `json:"baseRevision" form:"baseRevision" example:"0123456789abcdef0123456789abcdef"` // Server revision token of the baseline // 基线的服务端版本令牌
}

// FileSyncDelFile parameters for deleting a file during sync
// 同步删除文件参数
type FileSyncDelFile struct {
	Path            string `json:"path" form:"path" binding:"required" example:"DeletedFile.png"`               // File path // 文件路径
	PathHash        string `json:"pathHash" form:"pathHash" binding:"required" example:"dfhash789"`             // Path hash // 路径哈希
	BaseHash        string `json:"baseHash" form:"baseHash" example:"bhash789"`                                 // Content baseline // 内容基线
	BaseHashMissing bool   `json:"baseHashMissing" form:"baseHashMissing" example:"false"`                      // No trusted content baseline // 没有可信内容基线
	BaseRevision    string `json:"baseRevision" form:"baseRevision" example:"0123456789abcdef0123456789abcdef"` // Server revision token of the baseline // 基线的服务端版本令牌
}

// FileSyncRequest Synchronization request body
// 同步请求主体
type FileSyncRequest struct {
	Context      string                 `json:"context" form:"context" binding:"required" example:"task123"` // Context // 上下文
	Vault        string                 `json:"vault" form:"vault" binding:"required" example:"MyVault"`     // Vault name // 保险库名称
	LastTime     int64                  `json:"lastTime" form:"lastTime" example:"1700000000"`               // Last sync time // 最后同步时间
	BatchIndex   int                    `json:"batchIndex" form:"batchIndex" example:"0"`                    // Current batch index (0-based) // 当前批次索引（0 起）
	TotalBatches int                    `json:"totalBatches" form:"totalBatches" example:"1"`                // Total batch count // 总批次数
	Files        []FileSyncCheckRequest `json:"files" form:"files"`                                          // Files to check // 待检查文件列表
	DelFiles     []FileSyncDelFile      `json:"delFiles" form:"delFiles"`                                    // Files to delete // 待删除文件列表
	MissingFiles []FileSyncDelFile      `json:"missingFiles" form:"missingFiles"`                            // Missing files // 缺失文件列表
}

// NormalizeSyncBaseline normalizes every baseline-bearing entry of the request.
// NormalizeSyncBaseline 规范化请求中所有携带基线的条目。
func (r *FileSyncRequest) NormalizeSyncBaseline() {
	for i := range r.Files {
		r.Files[i].BaseHash, r.Files[i].BaseHashMissing = NormalizeBaseline(r.Files[i].BaseHash, r.Files[i].BaseHashMissing)
	}
	for i := range r.DelFiles {
		r.DelFiles[i].BaseHash, r.DelFiles[i].BaseHashMissing = NormalizeBaseline(r.DelFiles[i].BaseHash, r.DelFiles[i].BaseHashMissing)
	}
	for i := range r.MissingFiles {
		r.MissingFiles[i].BaseHash, r.MissingFiles[i].BaseHashMissing = NormalizeBaseline(r.MissingFiles[i].BaseHash, r.MissingFiles[i].BaseHashMissing)
	}
}

// FileUploadCompleteRequest Parameters for file upload completion
// 文件上传完成参数
type FileUploadCompleteRequest struct {
	SessionID string `json:"sessionId" binding:"required" example:"sess_123456"` // Upload session ID // 上传会话 ID
}

// FileGetRequest Request parameters for retrieving a single file
// FileGetRequest 用于获取单条文件的请求参数
type FileGetRequest struct {
	Vault     string `json:"vault" form:"vault" binding:"required" example:"MyVault"` // Vault name // 保险库名称
	Path      string `json:"path" form:"path" binding:"required" example:"Image.png"` // File path // 文件路径
	PathHash  string `json:"pathHash" form:"pathHash" example:"fhash123"`             // Path hash // 路径哈希
	IsRecycle bool   `json:"isRecycle" form:"isRecycle" example:"false"`              // Is in recycle bin // 是否在回收站
	Context   string `json:"context" form:"context" example:"ctx123"`                 // Context // 同步上下文
	// RangeRevision 可选。非空时要求附件当前 revision 与之严格相等，否则返回 HTTP 412。
	// 分片下载用它把同一文件的多个 Range 请求钉在同一版本上，避免同长度改动的分片混用。
	// RangeRevision is optional. When set, the attachment's current revision must equal it
	// exactly or the response is HTTP 412. Range downloads pin all slices of one file to
	// one revision so a same-length modification cannot be spliced in.
	RangeRevision string `json:"rangeRevision" form:"rangeRevision" example:"0123456789abcdef0123456789abcdef"` // Expected revision for Range requests // Range 请求期望的版本令牌
}

// FileListRequest Pagination parameters for retrieving the file list
// FileListRequest 获取文件列表的分页参数
type FileListRequest struct {
	Vault     string `json:"vault" form:"vault" binding:"required" example:"MyVault"` // Vault name // 保险库名称
	Keyword   string `json:"keyword" form:"keyword" example:"vacation"`               // Search keyword // 搜索关键词
	IsRecycle bool   `json:"isRecycle" form:"isRecycle" example:"false"`              // Is in recycle bin // 是否在回收站
	SortBy    string `json:"sortBy" form:"sortBy" example:"mtime"`                    // Sort by field // 排序字段
	SortOrder string `json:"sortOrder" form:"sortOrder" example:"desc"`               // Sort order // 排序顺序
}

// FileRenameRequest Parameters required for renaming a file
// FileRenameRequest 重命名文件所需参数
type FileRenameRequest struct {
	Vault       string `json:"vault" form:"vault" binding:"required" example:"MyVault"`          // Vault name // 保险库名称
	Path        string `json:"path" form:"path" binding:"required" example:"NewImage.png"`       // New path // 新路径
	PathHash    string `json:"pathHash" form:"pathHash" example:"nfhash123"`                     // New path hash // 新路径哈希
	OldPath     string `json:"oldPath" form:"oldPath" binding:"required" example:"OldImage.png"` // Old path // 旧路径
	OldPathHash string `json:"oldPathHash" form:"oldPathHash" example:"ofhash456"`               // Old path hash // 旧路径哈希
	Context     string `json:"context" form:"context" example:"ctx123"`                          // Context // 同步上下文
}

// ---------------- DTO / Response ----------------

// FileDTO File Data Transfer Object
// FileDTO 文件数据传输对象
type FileDTO struct {
	ID               int64      `json:"id" form:"id"`                     // File ID // 文件 ID
	Action           string     `json:"-"`                                // Action // 动作
	Path             string     `json:"path" form:"path"`                 // File path // 文件路径
	PathHash         string     `json:"pathHash" form:"pathHash"`         // Path hash // 路径哈希
	ContentHash      string     `json:"contentHash" form:"contentHash"`   // Content hash // 内容哈希
	SavePath         string     `json:"-"`                                // Internal save path // 内部保存路径
	Rename           int64      `json:"rename"`                           // Rename flag // 重命名标记
	Size             int64      `json:"size" form:"size"`                 // File size // 文件大小
	Ctime            int64      `json:"ctime" form:"ctime"`               // Creation timestamp // 创建时间戳
	Mtime            int64      `json:"mtime" form:"mtime"`               // Modification timestamp // 修改时间戳
	UpdatedTimestamp int64      `json:"lastTime" form:"updatedTimestamp"` // Updated timestamp // 更新时间戳
	UpdatedAt        timex.Time `json:"updatedAt"`                        // Updated at time // 更新时间
	CreatedAt        timex.Time `json:"createdAt"`                        // Created at time // 创建时间
	// Unchanged is set by Delete when the record was missing or already deleted (no write happened)
	// Unchanged 由 Delete 设置：记录不存在或已是删除状态，本次未写库（调用方据此不广播）
	Unchanged bool   `json:"-" form:"-"`
	Revision  string `json:"revision,omitempty"` // Server revision token // 服务端版本令牌
}

// ToSyncModifyMessage builds the FileSyncModifyMessage broadcast to other
// clients after a file write. It carries the revision token so receivers can
// record the update as a confirmed baseline. A nil receiver yields a zero
// value.
// ToSyncModifyMessage 构造文件写入后广播给其它客户端的 FileSyncModifyMessage，
// 带上版本令牌，使接收方能将这次更新记为已确认基线。接收者为 nil 时返回零值。
func (f *FileDTO) ToSyncModifyMessage() FileSyncModifyMessage {
	if f == nil {
		return FileSyncModifyMessage{}
	}
	return FileSyncModifyMessage{
		Path:             f.Path,
		PathHash:         f.PathHash,
		ContentHash:      f.ContentHash,
		Size:             f.Size,
		Ctime:            f.Ctime,
		Mtime:            f.Mtime,
		UpdatedTimestamp: f.UpdatedTimestamp,
		Revision:         f.Revision,
	}
}
