package dto

// NativeDirectoryMappingRequest creates or updates one native-directory mapping.
// The directory is addressed either by root + relativePath, or by a full path that
// must already sit inside one of the configured allowed roots.
// NativeDirectoryMappingRequest 创建或更新一条本地目录映射。目录可用
// root + relativePath 指定，也可用已位于配置允许根内的完整 path 指定。
type NativeDirectoryMappingRequest struct {
	Name            string   `json:"name" binding:"required" example:"Notes mirror"`       // Display name // 显示名称
	UID             int64    `json:"uid" binding:"required" example:"1"`                   // Owning user UID // 所属用户 UID
	VaultID         int64    `json:"vaultId" binding:"required" example:"1"`               // Vault ID // 库 ID
	Root            string   `json:"root" example:"/srv/fns-mirror"`                       // Allowed root // 允许根
	RelativePath    string   `json:"relativePath" example:"vault-a"`                       // Path under the root // 根下路径
	Path            string   `json:"path" example:"/srv/fns-mirror/vault-a"`               // Full path alternative // 完整路径替代写法
	Mode            string   `json:"mode" binding:"required,oneof=readonly bidirectional"` // readonly|bidirectional // 只读或双向
	IncludeNotes    *bool    `json:"includeNotes"`                                         // Include notes // 是否包含笔记
	IncludeFiles    *bool    `json:"includeAttachments"`                                   // Include attachments // 是否包含附件
	IncludeFolders  *bool    `json:"includeFolders"`                                       // Include folders // 是否包含文件夹
	IncludeSettings *bool    `json:"includeSettings"`                                      // Include settings // 是否包含配置
	Exclude         []string `json:"excludePatterns"`                                      // Glob exclude patterns // 排除通配模式
	Enabled         *bool    `json:"enabled"`                                              // Per-mapping switch // 逐映射开关
}

// NativeDirectorySettingsRequest toggles the global switch.
// NativeDirectorySettingsRequest 切换全局开关。
type NativeDirectorySettingsRequest struct {
	Enabled bool `json:"enabled"`
}

// NativeDirectoryActionRequest triggers one mapping action.
// NativeDirectoryActionRequest 触发一条映射操作。
type NativeDirectoryActionRequest struct {
	Action string `json:"action" binding:"required"` // enable|disable|scan|adopt|rescan|pause|resume
}

// NativeDirectoryConflictActionRequest resolves one conflict.
// NativeDirectoryConflictActionRequest 处理一条冲突。
type NativeDirectoryConflictActionRequest struct {
	Action string `json:"action" binding:"required"` // keep_server|keep_local|keep_both|skip
}

// NativeDirectoryOverview is the top-level admin view.
// NativeDirectoryOverview 是管理端总览。
type NativeDirectoryOverview struct {
	Enabled      bool                          `json:"enabled"`      // Global switch // 全局开关
	AllowedRoots []string                      `json:"allowedRoots"` // Configured allowed roots // 已配置允许根
	Mappings     []*NativeDirectoryMappingView `json:"mappings"`     // Configured mappings // 已配置映射
}

// NativeDirectoryMappingView is the admin-facing mapping record with live counters.
// NativeDirectoryMappingView 是带实时计数的管理端映射记录。
type NativeDirectoryMappingView struct {
	ID                    uint64   `json:"id"`
	Name                  string   `json:"name"`
	UID                   int64    `json:"uid"`
	VaultID               int64    `json:"vaultId"`
	VaultName             string   `json:"vaultName"`
	Root                  string   `json:"root"`
	RelativePath          string   `json:"relativePath"`
	Path                  string   `json:"path"`
	Mode                  string   `json:"mode"`
	IncludeNotes          bool     `json:"includeNotes"`
	IncludeFiles          bool     `json:"includeAttachments"`
	IncludeFolders        bool     `json:"includeFolders"`
	IncludeSettings       bool     `json:"includeSettings"`
	ExcludePatterns       []string `json:"excludePatterns"`
	Enabled               bool     `json:"enabled"`
	Initialized           bool     `json:"initialized"`
	Status                string   `json:"status"`
	LastScanAt            int64    `json:"lastScanAt,omitempty"`
	LastSyncAt            int64    `json:"lastSyncAt,omitempty"`
	SyncedCountsAvailable bool     `json:"syncedCountsAvailable"`
	SyncedFileCount       int64    `json:"syncedFileCount"`
	SyncedNoteCount       int64    `json:"syncedNoteCount"`
	SyncedAttachmentCount int64    `json:"syncedAttachmentCount"`
	SyncedFolderCount     int64    `json:"syncedFolderCount"`
	SyncedSettingCount    int64    `json:"syncedSettingCount"`
	PendingCount          int64    `json:"pendingCount"`
	FailedCount           int64    `json:"failedCount"`
	ConflictCount         int64    `json:"conflictCount"`
	LastError             string   `json:"lastError"`
}

// NativeDirectoryScanEntry is one preview row.
// NativeDirectoryScanEntry 是一条预检记录。
type NativeDirectoryScanEntry struct {
	Path       string `json:"path"`
	Kind       string `json:"kind"`
	Action     string `json:"action"`
	Reason     string `json:"reason"`
	LocalHash  string `json:"localHash,omitempty"`
	ServerHash string `json:"serverHash,omitempty"`
}

// NativeDirectoryScanPreview is the non-destructive first-scan result.
// NativeDirectoryScanPreview 是非破坏性首次扫描结果。
type NativeDirectoryScanPreview struct {
	MatchedCount    int                         `json:"matchedCount"`
	RemoteOnlyCount int                         `json:"remoteOnlyCount"`
	LocalOnlyCount  int                         `json:"localOnlyCount"`
	ConflictCount   int                         `json:"conflictCount"`
	Entries         []*NativeDirectoryScanEntry `json:"entries"`
	Truncated       bool                        `json:"truncated"`
}

// NativeDirectoryActionResult is returned by scan/adopt/enable/... actions.
// NativeDirectoryActionResult 由 scan/adopt/enable 等操作返回。
type NativeDirectoryActionResult struct {
	Action  string                      `json:"action"`
	Mapping *NativeDirectoryMappingView `json:"mapping"`
	Preview *NativeDirectoryScanPreview `json:"preview,omitempty"`
}

// NativeDirectoryConflictView is the admin-facing conflict record.
// NativeDirectoryConflictView 是管理端冲突记录。
type NativeDirectoryConflictView struct {
	ID             uint64 `json:"id"`
	MappingID      uint64 `json:"mappingId"`
	Path           string `json:"path"`
	Kind           string `json:"kind"`
	Reason         string `json:"reason"`
	LocalHash      string `json:"localHash"`
	ServerHash     string `json:"serverHash"`
	ServerRevision string `json:"serverRevision"`
	BaseHash       string `json:"baseHash"`
	LocalPath      string `json:"localPath,omitempty"`
	State          string `json:"state"`
	Resolution     string `json:"resolution,omitempty"`
	CreatedAt      string `json:"createdAt"`
}

// NativeDirectoryLegacyClient reports one currently connected legacy CLI client.
// NativeDirectoryLegacyClient 报告一个当前在线的旧版 CLI 客户端连接。
type NativeDirectoryLegacyClient struct {
	UID           string `json:"uid"`
	ClientName    string `json:"clientName"`
	ClientType    string `json:"clientType"`
	ClientVersion string `json:"clientVersion"`
	RemoteAddr    string `json:"remoteAddr"`
	TokenID       int64  `json:"tokenId"`
	StartTime     string `json:"startTime"`
}

// NativeDirectoryLegacyConfigHint holds strictly non-sensitive defaults extracted from a nearby FastNodeSync-CLI config file.
// NativeDirectoryLegacyConfigHint 仅保存从邻近 FastNodeSync-CLI 配置文件中提取的非敏感默认字段。
type NativeDirectoryLegacyConfigHint struct {
	VaultName          string   `json:"vaultName,omitempty"`
	IncludeNotes       *bool    `json:"includeNotes,omitempty"`
	IncludeAttachments *bool    `json:"includeAttachments,omitempty"`
	IncludeSettings    *bool    `json:"includeSettings,omitempty"`
	ExcludePatterns    []string `json:"excludePatterns,omitempty"`
}

// NativeDirectoryLegacyCandidate reports a directory under allowed-roots that contains a legacy .fns_state.json file.
// NativeDirectoryLegacyCandidate 报告 allowed-roots 下包含旧版 .fns_state.json 状态文件的目录。
type NativeDirectoryLegacyCandidate struct {
	Root            string                           `json:"root"`
	RelativePath    string                           `json:"relativePath"`
	Path            string                           `json:"path"`
	HasStateFile    bool                             `json:"hasStateFile"`
	AlreadyAdopted  bool                             `json:"alreadyAdopted"`
	SuggestedConfig *NativeDirectoryLegacyConfigHint `json:"suggestedConfig,omitempty"`
}

// NativeDirectoryMigrationCheck summarizes online legacy CLI clients and candidate directories for WebGUI migration.
// NativeDirectoryMigrationCheck 汇总在线旧版 CLI 客户端及候选迁移目录，供 WebGUI 迁移向导使用。
type NativeDirectoryMigrationCheck struct {
	OnlineLegacyClients []*NativeDirectoryLegacyClient    `json:"onlineLegacyClients"`
	Candidates          []*NativeDirectoryLegacyCandidate `json:"candidates"`
	ScanTruncated       bool                              `json:"scanTruncated"`
}
