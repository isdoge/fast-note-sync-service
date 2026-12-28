package dto

import "github.com/haierkeys/fast-note-sync-service/pkg/timex"

// FolderGetRequest Request parameters for retrieving a folder
// 获取文件夹的请求参数
type FolderGetRequest struct {
	Vault    string `json:"vault" form:"vault" binding:"required" example:"MyVault"` // Vault name // 保险库名称
	Path     string `json:"path" form:"path" example:"Projects/Work"`                // Folder path // 文件夹路径
	PathHash string `json:"pathHash" form:"pathHash" example:"fhash123"`             // Path hash // 路径哈希
}

// FolderListRequest Request parameters for retrieving a folder list
// 获取文件夹列表的请求参数
type FolderListRequest struct {
	Vault    string `json:"vault" form:"vault" binding:"required" example:"MyVault"` // Vault name // 保险库名称
	Path     string `json:"path" form:"path" example:"Projects"`                     // Folder path // 文件夹路径
	PathHash string `json:"pathHash" form:"pathHash" example:"fhash123"`             // Path hash // 路径哈希
}

// FolderCreateRequest Request parameters for creating a folder
// 创建文件夹请求参数
type FolderCreateRequest struct {
	Vault              string `json:"vault" form:"vault" binding:"required" example:"MyVault"`                     // Vault name // 保险库名称
	Path               string `json:"path" form:"path" binding:"required" example:"NewFolder"`                     // Folder path // 文件夹路径
	PathHash           string `json:"pathHash" form:"pathHash" example:"fhash456"`                                 // Path hash // 路径哈希
	Context            string `json:"context" form:"context" example:"ctx123"`                                     // Context // 同步上下文
	BaseHash           string `json:"baseHash" form:"baseHash" example:"bhash789"`                                 // Content baseline (folder hash may be empty) // 内容基线（目录哈希可空）
	BaseHashMissing    bool   `json:"baseHashMissing" form:"baseHashMissing" example:"false"`                      // No trusted content baseline // 没有可信内容基线
	BaseRevision       string `json:"baseRevision" form:"baseRevision" example:"0123456789abcdef0123456789abcdef"` // Server revision token of the baseline // 基线的服务端版本令牌
	IsConflictResolved bool   `json:"isConflictResolved" form:"isConflictResolved" example:"false"`                // Marks if conflict is resolved manually // 标记是否为手动解决冲突
	// Baseline 是内部条件提交契约，nil 保持旧的无条件写入。
	// A nil baseline keeps legacy unconditional writes.
	Baseline *BaselineCommit `json:"-" form:"-"`
	// 仅 WebSocket 同步可把已存在的活跃目录视为确认，其他条件写仍须匹配版本。
	// Only WebSocket sync may confirm a live folder without a matching revision.
	ConfirmIfActive bool `json:"-" form:"-"`
}

// FolderDeleteRequest Request parameters for deleting a folder
// 删除文件夹请求参数
type FolderDeleteRequest struct {
	Vault           string `json:"vault" form:"vault" binding:"required" example:"MyVault"`                     // Vault name // 保险库名称
	Path            string `json:"path" form:"path" binding:"required" example:"OldFolder"`                     // Folder path // 文件夹路径
	PathHash        string `json:"pathHash" form:"pathHash" example:"fhash789"`                                 // Path hash // 路径哈希
	Context         string `json:"context" form:"context" example:"ctx123"`                                     // Context // 同步上下文
	BaseHash        string `json:"baseHash" form:"baseHash" example:"bhash789"`                                 // Content baseline (folder hash may be empty) // 内容基线（目录哈希可空）
	BaseHashMissing bool   `json:"baseHashMissing" form:"baseHashMissing" example:"false"`                      // No trusted content baseline // 没有可信内容基线
	BaseRevision    string `json:"baseRevision" form:"baseRevision" example:"0123456789abcdef0123456789abcdef"` // Server revision token of the baseline // 基线的服务端版本令牌
	// Baseline is the conditional-commit contract, attached by baseline-mode
	// WebSocket handlers and by REST/MCP callers that sent baseline fields; nil keeps
	// the unconditional legacy write behavior.
	// Baseline 是条件提交契约，由基线模式 WebSocket 处理器及发送了基线字段的 REST/MCP
	// 调用方附加；nil 保持旧的无条件写入。
	Baseline *BaselineCommit `json:"-" form:"-"`
}

// FolderSyncCheckRequest Parameters for single record check during synchronization
// 同步检查单条记录的参数
type FolderSyncCheckRequest struct {
	Path         string `json:"path" form:"path" example:"FolderA"`                                          // Folder path // 文件夹路径
	PathHash     string `json:"pathHash" form:"pathHash" binding:"required" example:"fhash012"`              // Path hash // 路径哈希
	Mtime        int64  `json:"mtime" form:"mtime" binding:"required" example:"1700000000"`                  // Modification timestamp // 修改时间戳
	BaseRevision string `json:"baseRevision" form:"baseRevision" example:"0123456789abcdef0123456789abcdef"` // Server revision token of the baseline // 基线的服务端版本令牌
}

// FolderSyncDelFolder Parameters for deleting/missing folder during synchronization
// 同步删除/缺失文件夹的参数
type FolderSyncDelFolder struct {
	Path         string `json:"path" form:"path" binding:"required" example:"DeletedFolder"`                 // Folder path // 文件夹路径
	PathHash     string `json:"pathHash" form:"pathHash" binding:"required" example:"dfhash345"`             // Path hash // 路径哈希
	BaseRevision string `json:"baseRevision" form:"baseRevision" example:"0123456789abcdef0123456789abcdef"` // Server revision token of the baseline // 基线的服务端版本令牌
}

// FolderSyncRequest Synchronization request body
// 同步请求主体
type FolderSyncRequest struct {
	Context        string                   `json:"context" form:"context" example:"task123"`                // Context // 上下文
	Vault          string                   `json:"vault" form:"vault" binding:"required" example:"MyVault"` // Vault name // 保险库名称
	LastTime       int64                    `json:"lastTime" form:"lastTime" example:"1700000000"`           // Last sync time // 最后同步时间
	BatchIndex     int                      `json:"batchIndex" form:"batchIndex" example:"0"`                // Current batch index (0-based) // 当前批次索引（0 起）
	TotalBatches   int                      `json:"totalBatches" form:"totalBatches" example:"1"`            // Total batch count // 总批次数
	Folders        []FolderSyncCheckRequest `json:"folders" form:"folders"`                                  // Folders to check // 待检查文件夹列表
	DelFolders     []FolderSyncDelFolder    `json:"delFolders" form:"delFolders"`                            // Folders to delete // 待删除文件夹列表
	MissingFolders []FolderSyncDelFolder    `json:"missingFolders" form:"missingFolders"`                    // Missing folders // 缺失文件夹列表
}

// FolderRenameRequest Request parameters for folder renaming
// 文件夹重命名请求参数
type FolderRenameRequest struct {
	Vault       string `json:"vault" form:"vault" binding:"required" example:"MyVault"`               // Vault name // 保险库名称
	Path        string `json:"path" form:"path" binding:"required" example:"NewFolder"`               // Current path // 当前路径
	PathHash    string `json:"pathHash" form:"pathHash" binding:"required" example:"nfhash123"`       // Current path hash // 当前路径哈希
	OldPath     string `json:"oldPath" form:"oldPath" binding:"required" example:"OldFolder"`         // Old path // 旧路径
	OldPathHash string `json:"oldPathHash" form:"oldPathHash" binding:"required" example:"ofhash456"` // Old path hash // 旧路径哈希
	Context     string `json:"context" form:"context" example:"ctx123"`                               // Context // 同步上下文
}

// FolderContentRequest Request parameters for retrieving folder contents
// 获取文件夹内容的请求参数
type FolderContentRequest struct {
	Vault     string `json:"vault" form:"vault" binding:"required" example:"MyVault"` // Vault name // 保险库名称
	Path      string `json:"path" form:"path" example:"Projects"`                     // Folder path // 文件夹路径
	PathHash  string `json:"pathHash" form:"pathHash" example:"fhash123"`             // Path hash // 路径哈希
	SortBy    string `json:"sortBy" form:"sortBy" example:"mtime"`                    // Sort by field // 排序字段
	SortOrder string `json:"sortOrder" form:"sortOrder" example:"desc"`               // Sort order // 排序顺序
}

// FolderTreeRequest Request parameters for retrieving the folder tree
// 获取文件夹树的请求参数
type FolderTreeRequest struct {
	Vault string `json:"vault" form:"vault" binding:"required" example:"MyVault"` // Vault name // 保险库名称
	Depth int    `json:"depth" form:"depth" example:"3"`                          // Tree depth // 树深度
}

// ---------------- DTO / Response ----------------

// FolderDTO Folder data transfer object
// FolderDTO 文件夹数据传输对象
type FolderDTO struct {
	ID               int64      `json:"-" form:"id"`                      // Folder ID // 文件夹 ID
	Action           string     `json:"-" form:"action"`                  // Action // 动作
	Path             string     `json:"path" form:"path"`                 // Folder path // 文件夹路径
	PathHash         string     `json:"pathHash" form:"pathHash"`         // Path hash // 路径哈希值
	Level            int64      `json:"-" form:"level"`                   // Level // 层级
	FID              int64      `json:"-" form:"fid"`                     // Parent ID // 父 ID
	Ctime            int64      `json:"ctime" form:"ctime"`               // Creation timestamp // 创建时间戳
	Mtime            int64      `json:"mtime" form:"mtime"`               // Modification timestamp // 修改时间戳
	UpdatedTimestamp int64      `json:"lastTime" form:"updatedTimestamp"` // Record update timestamp // 记录更新时间戳
	UpdatedAt        timex.Time `json:"updatedAt"`                        // Updated at time // 更新时间
	CreatedAt        timex.Time `json:"createdAt"`                        // Created at time // 创建时间
	Revision         string     `json:"revision,omitempty"`               // Server revision token // 服务端版本令牌
	// Unchanged marks an idempotent create or delete that did not write to the database.
	// 重复创建或删除未写库，调用方据此跳过广播。
	Unchanged bool `json:"-" form:"-"`
}

// FolderTreeNode Folder tree node
// FolderTreeNode 文件夹树节点
type FolderTreeNode struct {
	Path      string            `json:"path"`               // Node path // 节点路径
	Name      string            `json:"name"`               // Node name // 节点名称
	NoteCount int               `json:"noteCount"`          // Note count // 笔记数量
	FileCount int               `json:"fileCount"`          // File count // 文件数量
	Children  []*FolderTreeNode `json:"children,omitempty"` // Child nodes // 子节点
}

// FolderTreeResponse Folder tree response structure
// FolderTreeResponse 文件夹树响应结构体
type FolderTreeResponse struct {
	Folders       []*FolderTreeNode `json:"folders"`       // Folder tree // 文件夹树
	RootNoteCount int               `json:"rootNoteCount"` // Note count in root // 根目录中的笔记数量
	RootFileCount int               `json:"rootFileCount"` // File count in root // 根目录中的文件数量
}
