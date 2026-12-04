package domain

import (
	"context"
	"time"
)

// Native directory resource kinds.
// 本地目录资源类型。
const (
	NativeDirKindNote    = "note"
	NativeDirKindFile    = "file"
	NativeDirKindFolder  = "folder"
	NativeDirKindSetting = "setting"
)

// Native directory mapping modes.
// 本地目录映射模式。
const (
	NativeDirModeReadonly      = "readonly"
	NativeDirModeBidirectional = "bidirectional"
)

// Native directory mapping statuses.
// 本地目录映射状态。
const (
	NativeDirStatusDisabled = "disabled"
	NativeDirStatusIdle     = "idle"
	NativeDirStatusRunning  = "running"
	NativeDirStatusPaused   = "paused"
	NativeDirStatusError    = "error"
	NativeDirStatusScanning = "scanning"
)

// Native directory baseline item states.
// 本地目录基线条目状态。
const (
	NativeDirItemStateSynced     = "synced"
	NativeDirItemStateServerOnly = "server_only"
	NativeDirItemStateLocalOnly  = "local_only"
	NativeDirItemStateConflict   = "conflict"
)

// Native directory task states.
// 本地目录任务状态。
const (
	NativeDirTaskStatePending = "pending"
	NativeDirTaskStateRunning = "running"
	NativeDirTaskStateDone    = "done"
	NativeDirTaskStateFailed  = "failed"
)

// Native directory task kinds.
// 本地目录任务类型。
const (
	NativeDirTaskKindReconcile = "reconcile"
	NativeDirTaskKindWriteback = "writeback"
)

// Native directory conflict states.
// 本地目录冲突状态。
const (
	NativeDirConflictStatePending  = "pending"
	NativeDirConflictStateResolved = "resolved"
	NativeDirConflictStateSkipped  = "skipped"
)

// Native directory conflict resolution actions.
// 本地目录冲突处理动作。
const (
	NativeDirConflictActionKeepServer = "keep_server"
	NativeDirConflictActionKeepLocal  = "keep_local"
	NativeDirConflictActionKeepBoth   = "keep_both"
	NativeDirConflictActionSkip       = "skip"
)

// NativeDirMapping is one administrator configured directory mapping.
// NativeDirMapping 是一条管理员配置的目录映射。
type NativeDirMapping struct {
	ID              uint64
	Name            string
	UID             int64
	VaultID         int64
	VaultName       string
	RootPath        string
	RelativePath    string
	Path            string
	Mode            string
	IncludeNotes    bool
	IncludeFiles    bool
	IncludeFolders  bool
	IncludeSettings bool
	ExcludePatterns []string
	Enabled         bool
	// Initialized becomes true only after an explicit adopt wrote baselines; a
	// mapping never writes to disk or server before that.
	// Initialized 仅在显式 adopt 写入基线后为 true；在此之前映射绝不写磁盘或服务端。
	Initialized bool
	Status      string
	LastScanAt  int64
	LastSyncAt  int64
	LastError   string
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

// NativeDirItem is the persisted baseline for one path in a mapping.
// NativeDirItem 是映射中一条路径的持久化基线。
type NativeDirItem struct {
	ID             uint64
	MappingID      uint64
	Path           string
	PathHash       string
	Kind           string
	ResourceID     int64
	BaseHash       string
	ServerHash     string
	ServerRevision string
	LocalHash      string
	LocalMtime     int64
	LocalSize      int64
	ServerMtime    int64
	State          string
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

// NativeDirTask is one persistent unit of work.
// NativeDirTask 是一条持久工作单元。
type NativeDirTask struct {
	ID        uint64
	MappingID uint64
	Kind      string
	Path      string
	State     string
	Attempts  int
	LastError string
	CreatedAt time.Time
	UpdatedAt time.Time
}

// NativeDirConflict is one recorded conflict between the server and the directory.
// NativeDirConflict 是一条服务端与目录之间的冲突记录。
type NativeDirConflict struct {
	ID             uint64
	MappingID      uint64
	Path           string
	Kind           string
	Reason         string
	LocalHash      string
	ServerHash     string
	ServerRevision string
	BaseHash       string
	LocalPath      string
	State          string
	Resolution     string
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

// NativeDirSyncedCounts holds synced baseline item counts broken down by kind.
// NativeDirSyncedCounts 按资源类型保存已同步基线条目计数。
type NativeDirSyncedCounts struct {
	Notes    int64
	Files    int64
	Folders  int64
	Settings int64
}

// NativeDirRepository persists native-directory mappings, baselines, tasks and
// conflicts. All rows live in the main database because mappings are
// platform-level admin objects addressing potentially any user's vault.
// NativeDirRepository 持久化本地目录映射、基线、任务与冲突。所有行都在主库，
// 因为映射是平台级管理对象，可指向任意用户的库。
type NativeDirRepository interface {
	ListMappings(ctx context.Context) ([]*NativeDirMapping, error)
	GetMapping(ctx context.Context, id uint64) (*NativeDirMapping, error)
	GetMappingByPath(ctx context.Context, path string) (*NativeDirMapping, error)
	CreateMapping(ctx context.Context, m *NativeDirMapping) error
	UpdateMapping(ctx context.Context, m *NativeDirMapping) error
	DeleteMapping(ctx context.Context, id uint64) error

	ListItems(ctx context.Context, mappingID uint64) ([]*NativeDirItem, error)
	GetItem(ctx context.Context, mappingID uint64, path string) (*NativeDirItem, error)
	UpsertItem(ctx context.Context, item *NativeDirItem) error
	DeleteItem(ctx context.Context, mappingID uint64, path string) error
	DeleteItems(ctx context.Context, mappingID uint64) error
	CountSyncedItemsByKind(ctx context.Context, mappingID uint64) (*NativeDirSyncedCounts, error)

	CreateTask(ctx context.Context, task *NativeDirTask) error
	UpdateTask(ctx context.Context, task *NativeDirTask) error
	ClaimPendingTask(ctx context.Context) (*NativeDirTask, error)
	HasPendingTask(ctx context.Context, mappingID uint64, kind string) (bool, error)
	ResetRunningTasks(ctx context.Context) error
	CountPendingTasks(ctx context.Context, mappingID uint64) (int64, error)
	CountFailedTasks(ctx context.Context, mappingID uint64) (int64, error)
	PurgeFinishedTasks(ctx context.Context, mappingID uint64) error
	CancelPendingTasks(ctx context.Context, mappingID uint64) error

	CreateConflict(ctx context.Context, c *NativeDirConflict) error
	GetConflict(ctx context.Context, id uint64) (*NativeDirConflict, error)
	ListConflicts(ctx context.Context, mappingID uint64, state string) ([]*NativeDirConflict, error)
	ListPendingConflictPaths(ctx context.Context, mappingID uint64) (map[string]bool, error)
	CountPendingConflicts(ctx context.Context, mappingID uint64) (int64, error)
	UpdateConflict(ctx context.Context, c *NativeDirConflict) error
	DeleteConflict(ctx context.Context, id uint64) error
	DeleteConflicts(ctx context.Context, mappingID uint64) error
}
