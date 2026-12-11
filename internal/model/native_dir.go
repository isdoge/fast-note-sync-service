package model

import "time"

// TableNameNativeDirMapping is the main-DB table that stores administrator
// configured native-directory mappings. Mappings are platform-level admin
// objects that address any user's vault, so they live in the main database
// instead of a tenant database.
// TableNameNativeDirMapping 是主库中保存管理员配置的本地目录映射的表。映射是
// 平台级管理对象，可指向任意用户的库，因此放在主库而非租户库。
const TableNameNativeDirMapping = "native_dir_mapping"

// NativeDirMapping persists one configured directory mapping.
// NativeDirMapping 持久化一条本地目录映射。
type NativeDirMapping struct {
	ID              uint64    `gorm:"column:id;primaryKey;autoIncrement" json:"id"`
	Name            string    `gorm:"column:name;type:varchar(255);default:''" json:"name"`
	UID             int64     `gorm:"column:uid;index:idx_native_dir_mapping_uid" json:"uid"`
	VaultID         int64     `gorm:"column:vault_id;index:idx_native_dir_mapping_vault" json:"vaultId"`
	VaultName       string    `gorm:"column:vault_name;type:varchar(1024);default:''" json:"vaultName"`
	RootPath        string    `gorm:"column:root_path;type:varchar(4096);default:''" json:"rootPath"`
	RelativePath    string    `gorm:"column:relative_path;type:varchar(2048);default:''" json:"relativePath"`
	Path            string    `gorm:"column:path;type:varchar(4096);default:'';index:idx_native_dir_mapping_path" json:"path"`
	Mode            string    `gorm:"column:mode;type:varchar(32);default:'readonly'" json:"mode"`
	IncludeNotes    bool      `gorm:"column:include_notes;default:true" json:"includeNotes"`
	IncludeFiles    bool      `gorm:"column:include_files;default:true" json:"includeFiles"`
	IncludeFolders  bool      `gorm:"column:include_folders;default:true" json:"includeFolders"`
	IncludeSettings bool      `gorm:"column:include_settings;default:false" json:"includeSettings"`
	ExcludePatterns string    `gorm:"column:exclude_patterns;type:text" json:"excludePatterns"`
	Enabled         bool      `gorm:"column:enabled;default:false" json:"enabled"`
	Initialized     bool      `gorm:"column:initialized;default:false" json:"initialized"`
	Status          string    `gorm:"column:status;type:varchar(32);default:'disabled'" json:"status"`
	LastScanAt      int64     `gorm:"column:last_scan_at;default:0" json:"lastScanAt"`
	LastSyncAt      int64     `gorm:"column:last_sync_at;default:0" json:"lastSyncAt"`
	LastError       string    `gorm:"column:last_error;type:text" json:"lastError"`
	CreatedAt       time.Time `gorm:"column:created_at" json:"createdAt"`
	UpdatedAt       time.Time `gorm:"column:updated_at" json:"updatedAt"`
}

// TableName NativeDirMapping's table name.
func (*NativeDirMapping) TableName() string { return TableNameNativeDirMapping }

// TableNameNativeDirItem is the per-mapping baseline table. It records the last
// content hash both sides agreed on (BaseHash) plus the observed hashes; the
// reconciler uses these hashes, never mtimes, to decide which side changed.
// TableNameNativeDirItem 是逐映射基线表，记录双方最后一致的内容哈希（BaseHash）
// 以及各自观察到的哈希；对账器只按哈希判断哪一侧发生了修改，绝不使用 mtime。
const TableNameNativeDirItem = "native_dir_item"

// NativeDirItem persists one path baseline for a mapping.
// NativeDirItem 持久化映射中一条路径的基线。
type NativeDirItem struct {
	ID             uint64    `gorm:"column:id;primaryKey;autoIncrement" json:"id"`
	MappingID      uint64    `gorm:"column:mapping_id;not null;uniqueIndex:idx_native_dir_item_mapping_path,priority:1" json:"mappingId"`
	Path           string    `gorm:"column:path;type:varchar(2048);not null;uniqueIndex:idx_native_dir_item_mapping_path,priority:2" json:"path"`
	PathHash       string    `gorm:"column:path_hash;type:varchar(64);default:''" json:"pathHash"`
	Kind           string    `gorm:"column:kind;type:varchar(16);default:'note'" json:"kind"`
	ResourceID     int64     `gorm:"column:resource_id;default:0" json:"resourceId"`
	BaseHash       string    `gorm:"column:base_hash;type:varchar(64);default:''" json:"baseHash"`
	ServerHash     string    `gorm:"column:server_hash;type:varchar(64);default:''" json:"serverHash"`
	ServerRevision string    `gorm:"column:server_revision;type:varchar(64);default:''" json:"serverRevision"`
	LocalHash      string    `gorm:"column:local_hash;type:varchar(64);default:''" json:"localHash"`
	LocalMtime     int64     `gorm:"column:local_mtime;default:0" json:"localMtime"`
	LocalSize      int64     `gorm:"column:local_size;default:0" json:"localSize"`
	ServerMtime    int64     `gorm:"column:server_mtime;default:0" json:"serverMtime"`
	State          string    `gorm:"column:state;type:varchar(32);default:'synced'" json:"state"`
	CreatedAt      time.Time `gorm:"column:created_at" json:"createdAt"`
	UpdatedAt      time.Time `gorm:"column:updated_at" json:"updatedAt"`
}

// TableName NativeDirItem's table name.
func (*NativeDirItem) TableName() string { return TableNameNativeDirItem }

// TableNameNativeDirTask is the persistent task queue table. Tasks survive a
// restart: tasks left in "running" are reset to "pending" on startup and
// re-executed against the then-current state.
// TableNameNativeDirTask 是持久任务队列表。任务跨重启保留：启动时把停在
// "running" 的任务重置为 "pending"，并按当时的真实状态重新执行。
const TableNameNativeDirTask = "native_dir_task"

// Native directory task states.
const (
	NativeDirTaskStatePending = "pending"
	NativeDirTaskStateRunning = "running"
	NativeDirTaskStateDone    = "done"
	NativeDirTaskStateFailed  = "failed"
)

// Native directory task kinds.
const (
	NativeDirTaskKindReconcile = "reconcile"
	NativeDirTaskKindWriteback = "writeback"
)

// NativeDirTask persists one queued unit of work.
// NativeDirTask 持久化一条排队的工作单元。
type NativeDirTask struct {
	ID        uint64    `gorm:"column:id;primaryKey;autoIncrement" json:"id"`
	MappingID uint64    `gorm:"column:mapping_id;index:idx_native_dir_task_mapping_state" json:"mappingId"`
	Kind      string    `gorm:"column:kind;type:varchar(32);default:'reconcile'" json:"kind"`
	Path      string    `gorm:"column:path;type:varchar(2048);default:''" json:"path"`
	State     string    `gorm:"column:state;type:varchar(16);default:'pending';index:idx_native_dir_task_mapping_state" json:"state"`
	Attempts  int       `gorm:"column:attempts;default:0" json:"attempts"`
	LastError string    `gorm:"column:last_error;type:text" json:"lastError"`
	CreatedAt time.Time `gorm:"column:created_at" json:"createdAt"`
	UpdatedAt time.Time `gorm:"column:updated_at" json:"updatedAt"`
}

// TableName NativeDirTask's table name.
func (*NativeDirTask) TableName() string { return TableNameNativeDirTask }

// TableNameNativeDirConflict is the conflict table. A conflict is recorded when
// both sides changed relative to the baseline, or when there is no trustworthy
// baseline and the contents differ. It is never resolved by guessing.
// TableNameNativeDirConflict 是冲突表。双方相对基线都发生修改，或没有可信基线且
// 内容不同时记录冲突；绝不靠猜测自动解决。
const TableNameNativeDirConflict = "native_dir_conflict"

// Native directory conflict states.
const (
	NativeDirConflictStatePending  = "pending"
	NativeDirConflictStateResolved = "resolved"
	NativeDirConflictStateSkipped  = "skipped"
)

// Native directory conflict resolution actions.
const (
	NativeDirConflictActionKeepServer = "keep_server"
	NativeDirConflictActionKeepLocal  = "keep_local"
	NativeDirConflictActionKeepBoth   = "keep_both"
	NativeDirConflictActionSkip       = "skip"
)

// NativeDirConflict persists one unresolved or resolved conflict.
// NativeDirConflict 持久化一条未解决或已解决的冲突。
type NativeDirConflict struct {
	ID             uint64    `gorm:"column:id;primaryKey;autoIncrement" json:"id"`
	MappingID      uint64    `gorm:"column:mapping_id;index:idx_native_dir_conflict_mapping_state" json:"mappingId"`
	Path           string    `gorm:"column:path;type:varchar(2048);default:''" json:"path"`
	Kind           string    `gorm:"column:kind;type:varchar(16);default:'note'" json:"kind"`
	Reason         string    `gorm:"column:reason;type:varchar(64);default:''" json:"reason"`
	LocalHash      string    `gorm:"column:local_hash;type:varchar(64);default:''" json:"localHash"`
	ServerHash     string    `gorm:"column:server_hash;type:varchar(64);default:''" json:"serverHash"`
	ServerRevision string    `gorm:"column:server_revision;type:varchar(64);default:''" json:"serverRevision"`
	BaseHash       string    `gorm:"column:base_hash;type:varchar(64);default:''" json:"baseHash"`
	LocalPath      string    `gorm:"column:local_path;type:varchar(4096);default:''" json:"localPath"`
	State          string    `gorm:"column:state;type:varchar(16);default:'pending';index:idx_native_dir_conflict_mapping_state" json:"state"`
	Resolution     string    `gorm:"column:resolution;type:varchar(32);default:''" json:"resolution"`
	CreatedAt      time.Time `gorm:"column:created_at" json:"createdAt"`
	UpdatedAt      time.Time `gorm:"column:updated_at" json:"updatedAt"`
}

// TableName NativeDirConflict's table name.
func (*NativeDirConflict) TableName() string { return TableNameNativeDirConflict }
