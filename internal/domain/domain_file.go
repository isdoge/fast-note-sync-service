package domain

import (
	"context"
	"time"
)

// FileAction 定义文件操作类型
type FileAction string

const (
	FileActionCreate FileAction = "create"
	FileActionModify FileAction = "modify"
	FileActionDelete FileAction = "delete"
)

// File 文件领域模型
type File struct {
	ID               int64
	VaultID          int64
	Action           FileAction
	FID              int64
	Path             string
	PathHash         string
	ContentHash      string
	SavePath         string
	Rename           int64
	ContentPurged    int64
	Size             int64
	Ctime            int64
	Mtime            int64
	UpdatedTimestamp int64
	Revision         string
	CreatedAt        time.Time
	UpdatedAt        time.Time
}

// IsDeleted 判断文件是否已删除
func (f *File) IsDeleted() bool {
	return f.Action == FileActionDelete
}

// IsCreated 判断文件是否为新建
func (f *File) IsCreated() bool {
	return f.Action == FileActionCreate
}

// IsModified 判断文件是否已修改
func (f *File) IsModified() bool {
	return f.Action == FileActionModify
}

// FileRepository 文件仓储接口
type FileRepository interface {
	// GetByID 根据 ID 获取文件
	GetByID(ctx context.Context, id, uid int64) (*File, error)

	// GetByPathHash 根据路径哈希获取文件
	// 哈希命中多个不同路径时返回 ErrAmbiguousPathHash；有路径时使用下方带路径的方法。
	GetByPathHash(ctx context.Context, pathHash string, vaultID, uid int64) (*File, error)

	// 带完整路径的查询，碰撞路径互不影响。
	GetByPathHashAndPath(ctx context.Context, pathHash, path string, vaultID, uid int64) (*File, error)

	// ListByPathHash 根据路径哈希获取文件列表（处理重复记录）
	ListByPathHash(ctx context.Context, pathHash string, vaultID, uid int64) ([]*File, error)

	// ListByPathsMeta 以路径为键批量获取元数据（含所有状态），同一路径多行时保留
	// updated_timestamp 最新的一条；分块查询，用于增量同步窗口外条目的比对。
	// ListByPathsMeta batch-queries metadata keyed by path (all statuses included);
	// for duplicate rows of one path the one with the latest updated_timestamp wins.
	// Chunked; used to diff out-of-window entries in incremental sync.
	ListByPathsMeta(ctx context.Context, paths []string, vaultID, uid int64) (map[string]*File, error)

	// 带完整路径的查询，碰撞路径互不影响。
	ListByPathHashAndPath(ctx context.Context, pathHash, path string, vaultID, uid int64) ([]*File, error)

	// GetByPath 根据路径获取文件
	GetByPath(ctx context.Context, path string, vaultID, uid int64) (*File, error)

	// GetByPathLike 根据路径后缀获取文件
	GetByPathLike(ctx context.Context, path string, vaultID, uid int64) (*File, error)

	// Create 创建文件
	Create(ctx context.Context, file *File, uid int64) (*File, error)

	// Update 更新文件
	Update(ctx context.Context, file *File, uid int64) (*File, error)

	// UpdateIfRevision 仅在行仍携带 expectedRevision 时更新附件（CAS）。
	UpdateIfRevision(ctx context.Context, file *File, expectedRevision string, uid int64) (bool, error)

	// UpdateMtime 更新文件修改时间
	UpdateMtime(ctx context.Context, mtime int64, id, uid int64) error

	// UpdateContentHashIfCurrent 仅在行内 content_hash 仍等于 expectedHash 时把
	// content_hash 就地改写为 newHash（CAS），且不刷新 updated_timestamp。
	// 用于存量大文件哈希口径迁移：内容未变，只是哈希算法升级，不应触发同步窗口。
	// UpdateContentHashIfCurrent rewrites content_hash in place only while the row still
	// carries expectedHash (CAS), leaving updated_timestamp untouched. Used by the
	// large-file hash migration: the content is unchanged, only the hash scheme moved.
	UpdateContentHashIfCurrent(ctx context.Context, id, uid int64, expectedHash, newHash string) (bool, error)

	// UpdateActionMtime 更新文件类型并修改时间
	UpdateActionMtime(ctx context.Context, action FileAction, mtime int64, id, uid int64) error

	// UpdateFID 仅更新文件的文件夹关联 ID，不更新 updated_timestamp
	// 用于 SyncResourceFID 内部整理，避免污染增量同步时间戳
	// Only updates the folder ID (FID), does not update updated_timestamp
	// Used by SyncResourceFID to avoid polluting incremental sync timestamps
	UpdateFID(ctx context.Context, id, fid, uid int64) error

	// Delete 物理删除文件
	Delete(ctx context.Context, id, uid int64) error

	// PurgeContentByTime 释放早于给定时间的已删除附件的磁盘文件，保留轻量墓碑行
	// （action=delete、content_purged=1、rename=2），且不刷新 updated_timestamp。
	// PurgeContentByTime releases stored payloads of expired tombstones while keeping a
	// lightweight metadata row (action=delete, content_purged=1, rename=2) and leaving
	// updated_timestamp untouched.
	PurgeContentByTime(ctx context.Context, timestamp, uid int64) error

	// PurgeContentByTimeAll 对所有用户执行 PurgeContentByTime
	PurgeContentByTimeAll(ctx context.Context, timestamp int64) error

	// List 分页获取文件列表
	List(ctx context.Context, vaultID int64, page, pageSize int, uid int64, keyword string, isRecycle bool, sortBy string, sortOrder string) ([]*File, error)

	// ListCount 获取文件数量
	ListCount(ctx context.Context, vaultID, uid int64, keyword string, isRecycle bool) (int64, error)

	// ListByUpdatedTimestamp 根据更新时间戳获取文件列表
	ListByUpdatedTimestamp(ctx context.Context, timestamp, vaultID, uid int64) ([]*File, error)

	// ListByUpdatedTimestampPage 根据更新时间戳分页获取文件列表
	ListByUpdatedTimestampPage(ctx context.Context, timestamp, vaultID, uid int64, offset, limit int) ([]*File, error)

	// ListLiveByIDBefore 按主键降序读取存活附件（排除删除/回收站），只返回 id < beforeID 的行
	// （beforeID <= 0 时从最大 id 开始），最多 limit 条。
	// 供全量备份等长遍历按主键游标翻页：页间已读行被删除或排序字段变化不会漏读未变资源。
	ListLiveByIDBefore(ctx context.Context, vaultID, uid, beforeID int64, limit int) ([]*File, error)

	// ListUpdatedByIDBefore 按主键降序读取 updated_timestamp > timestamp 的附件（含删除墓碑），
	// 只返回 id < beforeID 的行（beforeID <= 0 时从最大 id 开始），最多 limit 条。
	ListUpdatedByIDBefore(ctx context.Context, timestamp, vaultID, uid, beforeID int64, limit int) ([]*File, error)

	// ListByMtime 根据修改时间戳获取文件列表
	ListByMtime(ctx context.Context, timestamp, vaultID, uid int64) ([]*File, error)

	// CountSizeSum 获取文件数量和大小总和
	CountSizeSum(ctx context.Context, vaultID, uid int64) (*CountSizeResult, error)

	// ListByFID 根据文件夹ID获取文件列表
	ListByFID(ctx context.Context, fid, vaultID, uid int64, page, pageSize int, sortBy, sortOrder string) ([]*File, error)

	// ListByFIDCount 根据文件夹ID获取文件数量
	ListByFIDCount(ctx context.Context, fid, vaultID, uid int64) (int64, error)

	// ListByFIDs 根据多个文件夹ID获取文件列表（处理重复文件夹记录）
	ListByFIDs(ctx context.Context, fids []int64, vaultID, uid int64, page, pageSize int, sortBy, sortOrder string) ([]*File, error)

	// ListByFIDsCount 根据多个文件夹ID获取文件数量
	ListByFIDsCount(ctx context.Context, fids []int64, vaultID, uid int64) (int64, error)

	// CountByFIDs 按文件夹 ID 分组统计文件数量，一次查询取回所有传入 fid 的计数
	CountByFIDs(ctx context.Context, fids []int64, vaultID, uid int64) (map[int64]int64, error)

	// ListByIDs 根据ID列表获取文件列表
	ListByIDs(ctx context.Context, ids []int64, uid int64) ([]*File, error)

	// ListByPathPrefix 根据路径前缀获取文件列表
	ListByPathPrefix(ctx context.Context, pathPrefix string, vaultID, uid int64) ([]*File, error)

	// RecycleClear 清理回收站
	RecycleClear(ctx context.Context, path, pathHash string, vaultID, uid int64) error

	// DeleteByVaultID 物理删除仓库下的所有文件
	DeleteByVaultID(ctx context.Context, vaultID, uid int64) error
}
