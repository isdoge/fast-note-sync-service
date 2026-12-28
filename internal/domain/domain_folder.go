package domain

import (
	"context"
	"time"
)

// FolderAction 定义文件夹操作类型
type FolderAction string

const (
	FolderActionCreate FolderAction = "create"
	FolderActionModify FolderAction = "modify"
	FolderActionDelete FolderAction = "delete"
)

// Folder 文件夹领域模型
type Folder struct {
	ID               int64
	VaultID          int64
	Action           FolderAction
	Path             string
	PathHash         string
	Level            int64
	FID              int64
	Ctime            int64
	Mtime            int64
	UpdatedTimestamp int64
	Revision         string
	CreatedAt        time.Time
	UpdatedAt        time.Time
}

// IsDeleted 判断文件夹是否已删除
func (f *Folder) IsDeleted() bool {
	return f.Action == FolderActionDelete
}

// FolderRepository 文件夹仓储接口
type FolderRepository interface {
	// GetByID 根据ID获取文件夹
	GetByID(ctx context.Context, id, uid int64) (*Folder, error)

	// GetByPathHash 根据路径哈希获取文件夹
	// 哈希命中多个不同路径时返回 ErrAmbiguousPathHash；有路径时使用下方带路径的方法。
	GetByPathHash(ctx context.Context, pathHash string, vaultID, uid int64) (*Folder, error)

	// 带完整路径的查询，碰撞路径互不影响。
	GetByPathHashAndPath(ctx context.Context, pathHash, path string, vaultID, uid int64) (*Folder, error)

	// GetAllByPathHash 根据路径哈希获取所有匹配的文件夹（处理重复记录）
	GetAllByPathHash(ctx context.Context, pathHash string, vaultID, uid int64) ([]*Folder, error)

	// 带完整路径的查询，碰撞路径互不影响。
	GetAllByPathHashAndPath(ctx context.Context, pathHash, path string, vaultID, uid int64) ([]*Folder, error)

	// GetByFID 根据父级ID获取文件夹列表
	GetByFID(ctx context.Context, fid int64, vaultID, uid int64) ([]*Folder, error)

	// Create 创建文件夹
	Create(ctx context.Context, folder *Folder, uid int64) (*Folder, error)

	// CreateIfAbsent atomically creates the folder only while no row exists for its
	// path; otherwise returns the existing latest row with created=false.
	// CreateIfAbsent 仅当路径尚不存在任何行时原子创建目录；否则返回当前最新行且 created=false。
	CreateIfAbsent(ctx context.Context, folder *Folder, uid int64) (*Folder, bool, error)

	// Update 更新文件夹
	Update(ctx context.Context, folder *Folder, uid int64) (*Folder, error)

	// UpdateIfRevision 仅在行仍携带 expectedRevision 时更新目录（CAS）。
	UpdateIfRevision(ctx context.Context, folder *Folder, expectedRevision string, uid int64) (bool, error)

	// ListByPathsMeta 按完整路径批量获取目录元数据（含墓碑），用于窗口外补查。
	ListByPathsMeta(ctx context.Context, paths []string, vaultID, uid int64) (map[string]*Folder, error)

	// Delete 物理删除文件夹
	Delete(ctx context.Context, id, uid int64) error

	// ListByUpdatedTimestamp 根据更新时间戳获取文件夹列表
	ListByUpdatedTimestamp(ctx context.Context, timestamp, vaultID, uid int64) ([]*Folder, error)

	// ListByPathPrefix 获取指定路径下的子文件夹
	ListByPathPrefix(ctx context.Context, pathPrefix string, vaultID, uid int64) ([]*Folder, error)

	// List 获取指定仓库下的所有文件夹
	List(ctx context.Context, vaultID int64, uid int64) ([]*Folder, error)
	// ListAll 获取该用户所有的文件夹
	ListAll(ctx context.Context, uid int64) ([]*Folder, error)

	// DeleteByVaultID 删除仓库下的所有文件夹记录
	DeleteByVaultID(ctx context.Context, vaultID, uid int64) error
}
