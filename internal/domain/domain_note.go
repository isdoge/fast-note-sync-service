// Package domain 定义领域模型和接口
package domain

import (
	"context"
	"time"
)

// NoteAction 定义笔记操作类型
type NoteAction string

const (
	NoteActionCreate NoteAction = "create"
	NoteActionModify NoteAction = "modify"
	NoteActionDelete NoteAction = "delete"
)

// Note 笔记领域模型
type Note struct {
	ID                      int64
	VaultID                 int64
	Action                  NoteAction
	Rename                  int64
	ContentPurged           int64
	FID                     int64
	Path                    string
	PathHash                string
	Content                 string
	ContentHash             string
	ContentLastSnapshot     string
	ContentLastSnapshotHash string
	Version                 int64
	ClientName              string
	ClientType              string
	ClientVersion           string
	Size                    int64
	Ctime                   int64
	Mtime                   int64
	UpdatedTimestamp        int64
	Revision                string
	CreatedAt               time.Time
	UpdatedAt               time.Time
}

// SearchHit is one full-text/path search result carrying the note row plus
// the raw matched text so the caller can build a context snippet.
// SearchHit 是一条全文/路径搜索结果，带笔记原始行与匹配文本，便于上层构造上下文片段。
type SearchHit struct {
	Note      *Note
	MatchText string
	// Snippet is a short window of the note body around the first match, so a
	// caller can show context without shipping the whole note.
	// Snippet 是正文中第一处命中附近的短窗口，便于调用方展示上下文而无需返回整篇正文。
	Snippet string
}

// CountSizeResult 统计结果
type CountSizeResult struct {
	Count int64
	Size  int64
}

// IsDeleted 判断笔记是否已删除
func (n *Note) IsDeleted() bool {
	return n.Action == NoteActionDelete
}

// IsCreated 判断笔记是否为新建
func (n *Note) IsCreated() bool {
	return n.Action == NoteActionCreate
}

// IsModified 判断笔记是否已修改
func (n *Note) IsModified() bool {
	return n.Action == NoteActionModify
}

// NoteRepository 笔记仓储接口
type NoteRepository interface {
	// GetByID 根据ID获取笔记
	GetByID(ctx context.Context, id, uid int64) (*Note, error)

	// GetMetaByID 根据ID获取笔记元数据（不读取磁盘正文/快照文件）
	GetMetaByID(ctx context.Context, id, uid int64) (*Note, error)

	// GetByPathHash 根据路径哈希获取笔记（排除已删除）
	// 哈希命中多个不同路径时返回 ErrAmbiguousPathHash；有路径时使用下方带路径的方法。
	GetByPathHash(ctx context.Context, pathHash string, vaultID, uid int64) (*Note, error)

	// GetMetaByPathHash 根据路径哈希获取笔记元数据（不读取磁盘正文/快照文件；includeDeleted 为 true 时包含已删除）
	// 哈希命中多个不同路径时返回 ErrAmbiguousPathHash。
	GetMetaByPathHash(ctx context.Context, pathHash string, vaultID, uid int64, includeDeleted bool) (*Note, error)

	// 带完整路径的查询，碰撞路径互不影响。
	GetByPathHashAndPath(ctx context.Context, pathHash, path string, vaultID, uid int64) (*Note, error)

	// GetByPathHashIncludeRecycle 根据路径哈希获取笔记（可选包含回收站）
	GetByPathHashIncludeRecycle(ctx context.Context, pathHash string, vaultID, uid int64, isRecycle bool) (*Note, error)

	// 带完整路径的查询，碰撞路径互不影响。
	GetByPathHashAndPathIncludeRecycle(ctx context.Context, pathHash, path string, vaultID, uid int64, isRecycle bool) (*Note, error)

	// GetMetaByPathHashAndPathIncludeRecycle 按完整路径与路径哈希获取笔记元数据（不读取正文/快照文件），
	// 状态过滤与歧义守卫与 GetByPathHashAndPathIncludeRecycle 一致。
	GetMetaByPathHashAndPathIncludeRecycle(ctx context.Context, pathHash, path string, vaultID, uid int64, isRecycle bool) (*Note, error)

	// GetAllByPathHash 根据路径哈希获取笔记（包含所有状态）
	GetAllByPathHash(ctx context.Context, pathHash string, vaultID, uid int64) (*Note, error)

	// 带完整路径的查询，碰撞路径互不影响。
	GetAllByPathHashAndPath(ctx context.Context, pathHash, path string, vaultID, uid int64) (*Note, error)

	// ListByPathHash 根据路径哈希获取笔记列表（处理重复记录）
	ListByPathHash(ctx context.Context, pathHash string, vaultID, uid int64) ([]*Note, error)

	// 带完整路径的查询，碰撞路径互不影响。
	ListByPathHashAndPath(ctx context.Context, pathHash, path string, vaultID, uid int64) ([]*Note, error)

	// ListByPathHashesMeta 单次查询批量获取一组路径哈希对应的笔记元数据（不读正文，含所有状态）
	// 用于批量存在性预检查，避免逐条查询的 N+1
	ListByPathHashesMeta(ctx context.Context, pathHashes []string, vaultID, uid int64) (map[string]*Note, error)

	// ListByPathsMeta 以路径为键批量获取元数据，不读取正文。
	ListByPathsMeta(ctx context.Context, paths []string, vaultID, uid int64) (map[string]*Note, error)

	// GetByPath 根据路径获取笔记
	GetByPath(ctx context.Context, path string, vaultID, uid int64) (*Note, error)

	// Create 创建笔记
	Create(ctx context.Context, note *Note, uid int64) (*Note, error)

	// Update 更新笔记
	Update(ctx context.Context, note *Note, uid int64) (*Note, error)

	// UpdateIfRevision 仅在行仍携带 expectedRevision 时更新笔记（CAS）；行已变化返回 false。
	// UpdateIfRevision applies the note update only when the row still carries
	// expectedRevision; returns false when another device moved it.
	UpdateIfRevision(ctx context.Context, note *Note, expectedRevision string, uid int64) (bool, error)

	// UpdateDeleteIfRevision 仅在行仍携带 expectedRevision 时把笔记软删除（CAS）。
	UpdateDeleteIfRevision(ctx context.Context, note *Note, expectedRevision string, uid int64) (bool, error)

	// UpdateDelete 更新笔记为删除状态
	UpdateDelete(ctx context.Context, note *Note, uid int64) error

	// UpdateMtime 更新笔记修改时间
	UpdateMtime(ctx context.Context, mtime int64, id, uid int64) error

	// UpdateContentHashIfCurrent 仅在行内 content_hash 仍等于 expectedHash 时把
	// content_hash 就地改写为 newHash（CAS），且不刷新 updated_timestamp 或 revision。
	// 用于旧版非 BMP 笔记码点哈希向 UTF-16 口径静默迁移。
	// UpdateContentHashIfCurrent rewrites content_hash in place only while the row still
	// carries expectedHash (CAS), leaving updated_timestamp and revision untouched. Used
	// to realign legacy codepoint note hashes onto UTF-16 without triggering sync churn.
	UpdateContentHashIfCurrent(ctx context.Context, id, uid int64, expectedHash, newHash string) (bool, error)

	// UpdateActionMtime 更新笔记类型并修改时间
	UpdateActionMtime(ctx context.Context, action NoteAction, mtime int64, id, uid int64) error

	// UpdateFID 仅更新笔记的文件夹关联 ID，不更新 updated_timestamp
	// 用于 SyncResourceFID 内部整理，避免污染增量同步时间戳
	// Only updates the folder ID (FID), does not update updated_timestamp
	// Used by SyncResourceFID to avoid polluting incremental sync timestamps
	UpdateFID(ctx context.Context, id, fid, uid int64) error

	// UpdateSnapshot 更新笔记快照
	UpdateSnapshot(ctx context.Context, snapshot, snapshotHash string, version, id, uid int64) error

	// Delete 物理删除笔记
	Delete(ctx context.Context, id, vaultID, uid int64) error

	// PurgeContentByTime 清理早于给定时间的已删除笔记正文（磁盘正文与历史快照），
	// 但保留轻量墓碑行（action=delete、content_purged=1、rename=2），且不刷新
	// updated_timestamp，使离线设备回连时仍能收到删除通知并阻止复活。
	// 返回本次清理正文的笔记 ID，供调用方清理关联的 note_history 记录。
	// PurgeContentByTime releases the stored body/history of expired tombstones while
	// keeping a lightweight metadata row (action=delete, content_purged=1, rename=2)
	// without touching updated_timestamp, so offline clients still learn about the
	// deletion and cannot resurrect it. Returns the purged note IDs.
	PurgeContentByTime(ctx context.Context, timestamp, uid int64) ([]int64, error)

	// List 分页获取笔记列表
	// searchMode: path(默认), content, regex
	// sortBy: mtime(默认), ctime, path
	// sortOrder: desc(默认), asc
	// paths: 逗号分隔的精确路径列表，非空时忽略 keyword 做 IN 查询
	List(ctx context.Context, vaultID int64, page, pageSize int, uid int64, keyword string, isRecycle bool, searchMode string, searchContent bool, sortBy string, sortOrder string, paths []string) ([]*Note, error)

	// ListMeta 分页获取笔记元数据列表（不读取磁盘正文/快照文件）
	// 过滤、排序、分页与 paths 精确路径筛选语义与 List 一致，只是不加载正文。
	ListMeta(ctx context.Context, vaultID int64, page, pageSize int, uid int64, keyword string, isRecycle bool, searchMode string, searchContent bool, sortBy string, sortOrder string, paths []string) ([]*Note, error)

	// ListCount 获取笔记数量
	// searchMode: path(默认), content, regex
	ListCount(ctx context.Context, vaultID, uid int64, keyword string, isRecycle bool, searchMode string, searchContent bool, paths []string) (int64, error)

	// ListByUpdatedTimestamp 根据更新时间戳获取笔记列表
	ListByUpdatedTimestamp(ctx context.Context, timestamp, vaultID, uid int64) ([]*Note, error)

	// ListByUpdatedTimestampPage 根据更新时间戳分页获取笔记列表
	ListByUpdatedTimestampPage(ctx context.Context, timestamp, vaultID, uid int64, offset, limit int) ([]*Note, error)

	// ListLiveByIDBefore 按主键降序读取存活笔记（排除删除/回收站），只返回 id < beforeID 的行
	// （beforeID <= 0 时从最大 id 开始），最多 limit 条。
	// 供全量备份等长遍历按主键游标翻页：页间已读行被删除或排序字段变化不会漏读未变资源。
	ListLiveByIDBefore(ctx context.Context, vaultID, uid, beforeID int64, limit int) ([]*Note, error)

	// ListUpdatedByIDBefore 按主键降序读取 updated_timestamp > timestamp 的笔记（含删除墓碑），
	// 只返回 id < beforeID 的行（beforeID <= 0 时从最大 id 开始），最多 limit 条。
	ListUpdatedByIDBefore(ctx context.Context, timestamp, vaultID, uid, beforeID int64, limit int) ([]*Note, error)

	// ListByUpdatedTimestampMeta 根据更新时间戳获取笔记元数据列表（不读取正文/快照文件）
	// 用于同步下发的差量比对路径，避免对未变更笔记做无谓的磁盘 IO
	ListByUpdatedTimestampMeta(ctx context.Context, timestamp, vaultID, uid int64) ([]*Note, error)

	// ListByUpdatedTimestampPageMeta 是 ListByUpdatedTimestampMeta 的分页变体
	ListByUpdatedTimestampPageMeta(ctx context.Context, timestamp, vaultID, uid int64, offset, limit int) ([]*Note, error)

	// ListContentUnchanged 获取内容未变更的笔记列表
	ListContentUnchanged(ctx context.Context, uid int64) ([]*Note, error)

	// ListContentUnchangedMeta 仅读取需要快照的笔记元数据（不读取磁盘正文/快照文件），
	// 筛选条件与 ListContentUnchanged 一致；缺正文的幽灵笔记不再阻断整个用户的历史续扫。
	ListContentUnchangedMeta(ctx context.Context, uid int64) ([]*Note, error)

	// CountSizeSum 获取笔记数量和大小总和
	CountSizeSum(ctx context.Context, vaultID, uid int64) (*CountSizeResult, error)

	// ListByFID 根据文件夹ID获取笔记列表
	ListByFID(ctx context.Context, fid, vaultID, uid int64, page, pageSize int, sortBy, sortOrder string) ([]*Note, error)

	// ListByFIDCount 根据文件夹ID获取笔记数量
	ListByFIDCount(ctx context.Context, fid, vaultID, uid int64) (int64, error)

	// ListByFIDs 根据多个文件夹ID获取笔记列表（处理重复文件夹记录）
	ListByFIDs(ctx context.Context, fids []int64, vaultID, uid int64, page, pageSize int, sortBy, sortOrder string) ([]*Note, error)

	// ListByFIDsCount 根据多个文件夹ID获取笔记数量
	ListByFIDsCount(ctx context.Context, fids []int64, vaultID, uid int64) (int64, error)

	// CountByFIDs 按文件夹 ID 分组统计笔记数量，一次查询取回所有传入 fid 的计数
	CountByFIDs(ctx context.Context, fids []int64, vaultID, uid int64) (map[int64]int64, error)

	// ListByIDs 根据ID列表获取笔记列表
	ListByIDs(ctx context.Context, ids []int64, uid int64) ([]*Note, error)

	// ListByIDsMeta 根据ID列表获取笔记元数据列表（不读取磁盘正文/快照文件）
	ListByIDsMeta(ctx context.Context, ids []int64, uid int64) ([]*Note, error)

	// SearchHits runs a full-text (Bleve) or path (LIKE) search and returns hits
	// in rank order, each carrying the note row and the raw matched text.
	// searchMode: "content" -> Bleve full text, anything else -> path LIKE.
	// SearchHits 执行全文(Bleve)或路径(LIKE)搜索，按相关度顺序返回命中项，
	// 每项带笔记行与匹配到的原文。searchMode: "content" 走全文，其余走路径模糊匹配。
	SearchHits(ctx context.Context, vaultID int64, uid int64, keyword string, searchMode string, isRecycle bool, sortBy string, sortOrder string, limit, offset int) ([]*SearchHit, int, error)

	// ListMetaByVault returns every live note in a vault WITHOUT loading its body.
	// Used by vault-wide analyses (broken links, orphans) that only need paths/hashes.
	// ListMetaByVault 返回库内全部存活笔记，但不加载正文。
	// 供只依赖路径/哈希的全库分析（失效链接、孤儿笔记）使用。
	ListMetaByVault(ctx context.Context, vaultID, uid int64) ([]*Note, error)

	// ListByPathPrefix 根据路径前缀获取笔记列表
	ListByPathPrefix(ctx context.Context, pathPrefix string, vaultID, uid int64) ([]*Note, error)

	// RecycleClear 清理回收站
	RecycleClear(ctx context.Context, path, pathHash string, vaultID, uid int64) error

	// DeleteByVaultID 物理删除仓库下的所有笔记
	DeleteByVaultID(ctx context.Context, vaultID, uid int64) error

	// RebuildVaultIndex 从数据库和物理文件内容重建指定仓库的索引
	// RebuildVaultIndex rebuilds index from database and file contents for a specific vault
	RebuildVaultIndex(ctx context.Context, uid, vaultID int64) error
}
