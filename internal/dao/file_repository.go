// Package dao implements the data access layer
// Package dao 实现数据访问层
package dao

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/haierkeys/fast-note-sync-service/internal/domain"
	"github.com/haierkeys/fast-note-sync-service/internal/model"
	"github.com/haierkeys/fast-note-sync-service/internal/query"
	"github.com/haierkeys/fast-note-sync-service/pkg/app"
	"github.com/haierkeys/fast-note-sync-service/pkg/timex"
	"github.com/haierkeys/fast-note-sync-service/pkg/util"
	"go.uber.org/zap"
	"gorm.io/gen/field"
	"gorm.io/gorm"
)

// fileRepository implements domain.FileRepository interface
// fileRepository 实现 domain.FileRepository 接口
type fileRepository struct {
	dao             *Dao
	customPrefixKey string
}

// NewFileRepository creates FileRepository instance
// NewFileRepository 创建 FileRepository 实例
func NewFileRepository(dao *Dao) domain.FileRepository {
	return &fileRepository{dao: dao, customPrefixKey: "user_file_"}
}

func (r *fileRepository) GetKey(uid int64) string {
	return r.customPrefixKey + strconv.FormatInt(uid, 10)
}

func init() {
	RegisterModel(ModelConfig{
		Name: "File",
		RepoFactory: func(d *Dao) daoDBCustomKey {
			return NewFileRepository(d).(daoDBCustomKey)
		},
	})
}

// file gets the file query object
// file 获取文件查询对象
func (r *fileRepository) file(uid int64) *query.Query {
	return r.dao.QueryWithOnceInit(func(g *gorm.DB) error {
		return model.AutoMigrate(g, "File")
	}, r.GetKey(uid)+"#file", r.GetKey(uid))
}

// toDomain converts database model to domain model
// toDomain 将数据库模型转换为领域模型
func (r *fileRepository) toDomain(m *model.File, uid int64) *domain.File {
	if m == nil {
		return nil
	}
	file := &domain.File{
		ID:               m.ID,
		VaultID:          m.VaultID,
		Action:           domain.FileAction(m.Action),
		FID:              m.FID,
		Path:             m.Path,
		PathHash:         m.PathHash,
		ContentHash:      m.ContentHash,
		SavePath:         m.SavePath,
		Rename:           m.Rename,
		ContentPurged:    m.ContentPurged,
		Size:             m.Size,
		Ctime:            m.Ctime,
		Mtime:            m.Mtime,
		UpdatedTimestamp: m.UpdatedTimestamp,
		Revision:         m.Revision,
		CreatedAt:        time.Time(m.CreatedAt),
		UpdatedAt:        time.Time(m.UpdatedAt),
	}
	r.fillFilePath(uid, file)
	return file
}

// toModel converts domain model to database model
// toModel 将领域模型转换为数据库模型
func (r *fileRepository) toModel(file *domain.File) *model.File {
	if file == nil {
		return nil
	}
	return &model.File{
		ID:               file.ID,
		VaultID:          file.VaultID,
		Action:           string(file.Action),
		FID:              file.FID,
		Path:             file.Path,
		PathHash:         file.PathHash,
		ContentHash:      file.ContentHash,
		SavePath:         file.SavePath,
		Rename:           file.Rename,
		ContentPurged:    file.ContentPurged,
		Size:             file.Size,
		Ctime:            file.Ctime,
		Mtime:            file.Mtime,
		UpdatedTimestamp: file.UpdatedTimestamp,
		Revision:         file.Revision,
		CreatedAt:        timex.Time(file.CreatedAt),
		UpdatedAt:        timex.Time(file.UpdatedAt),
	}
}

// fileMigratedCache 记录已确认"无需再做旧路径迁移检查"的文件（key: "uid_fileID"），
// 用于跳过 fillFilePath 热路径上重复的 os.Stat 调用。一个文件的迁移状态只会从
// "待确认" 变为 "已确认"，不会反向变化，因此正向缓存是安全的；进程重启后重新探测。
// fileMigratedCache records files (key: "uid_fileID") that have been confirmed to need
// no further legacy-path migration check, to skip the repeated os.Stat calls on the
// fillFilePath hot path. A file's migration status only ever moves from "unconfirmed"
// to "confirmed", never back, so this positive-only cache is safe; it resets on restart.
var fileMigratedCache sync.Map

// fillFilePath fills file SavePath and handles old file migration
// fillFilePath 填充文件的保存路径并处理旧文件迁移
func (r *fileRepository) fillFilePath(uid int64, f *domain.File) {
	if f == nil {
		return
	}
	folderPath := r.dao.GetFileFolderPath(uid, f.ID)
	standardPath := filepath.Join(folderPath, "file.dat")

	// Record original SavePath for migration check
	// 记录原始 SavePath 以便进行迁移检查
	oldSavePath := f.SavePath

	// Update to standard path
	// 更新为标准路径
	f.SavePath = standardPath

	// 没有旧路径信息可迁移，天然无需 Stat
	// No legacy path to migrate from, so no Stat is ever needed
	if oldSavePath == "" || oldSavePath == standardPath {
		return
	}

	cacheKey := strconv.FormatInt(uid, 10) + "_" + strconv.FormatInt(f.ID, 10)
	if _, confirmed := fileMigratedCache.Load(cacheKey); confirmed {
		return
	}

	// Migrate only if standard path doesn't exist, old path is provided, and old file exists on disk
	// 仅在标准路径不存在，且明确给出了旧路径，且旧文件确实存在磁盘上时才执行迁移
	settled := true
	if _, err := os.Stat(standardPath); os.IsNotExist(err) {
		if _, errOld := os.Stat(oldSavePath); errOld == nil {
			// 只有在确定要移动文件时才创建目录
			_ = os.MkdirAll(folderPath, 0755)
			_ = os.Rename(oldSavePath, standardPath)
		} else {
			// 新旧路径均不存在（孤立记录），状态尚未确定，不写入缓存，
			// 保留后续重试自愈的可能（例如旧文件被人工恢复）
			// Neither path has the file (orphaned record) — status isn't settled,
			// don't cache, so a later retry can still self-heal (e.g. if the old
			// file gets manually restored).
			settled = false
		}
	}
	if settled {
		fileMigratedCache.Store(cacheKey, struct{}{})
	}
}

// GetByID retrieves file by ID
// GetByID 根据 ID 获取文件
func (r *fileRepository) GetByID(ctx context.Context, id, uid int64) (*domain.File, error) {
	u := r.file(uid).File
	m, err := u.WithContext(ctx).Where(u.ID.Eq(id)).First()
	if err != nil {
		return nil, err
	}
	return r.toDomain(m, uid), nil
}

// GetByPathHash retrieves file by path hash, preferring a live row over a tombstone.
// The same (vault_id, path_hash) can hold both a rename tombstone (action='delete') and a
// later live row (a.png renamed to b.png, then a.png re-created). A plain First() orders by
// primary key and returns the stale tombstone, so deleting the live file was treated as
// "already deleted". Live rows come first, then the newest id.
// GetByPathHash 根据路径哈希获取文件，活跃行优先于墓碑行。
// 同一 (vault_id, path_hash) 可能并存一条改名留下的墓碑行与一条后建的活跃行（a.png 改名为
// b.png 后又新建 a.png）。直接 First() 按主键升序会拿到旧墓碑行，删除活跃文件时被当成
// "早已删除"。这里活跃行优先，其次取 id 较新者。
func (r *fileRepository) GetByPathHash(ctx context.Context, pathHash string, vaultID, uid int64) (*domain.File, error) {
	u := r.file(uid).File
	if err := requireUnambiguousPath(u.WithContext(ctx).Where(u.VaultID.Eq(vaultID), u.PathHash.Eq(pathHash)).UnderlyingDB()); err != nil {
		return nil, err
	}
	var m model.File
	err := u.WithContext(ctx).Where(
		u.VaultID.Eq(vaultID),
		u.PathHash.Eq(pathHash),
	).UnderlyingDB().
		Order("CASE WHEN action = 'delete' THEN 1 ELSE 0 END ASC, id DESC").
		First(&m).Error
	if err != nil {
		return nil, err
	}
	return r.toDomain(&m, uid), nil
}

// ListByPathHash retrieves file list by path hash (handling duplicate records)
// ListByPathHash 根据路径哈希获取文件列表（处理重复记录）
func (r *fileRepository) ListByPathHash(ctx context.Context, pathHash string, vaultID, uid int64) ([]*domain.File, error) {
	u := r.file(uid).File
	mList, err := u.WithContext(ctx).Where(
		u.VaultID.Eq(vaultID),
		u.PathHash.Eq(pathHash),
	).Find()
	if err != nil {
		return nil, err
	}
	var list []*domain.File
	for _, m := range mList {
		list = append(list, r.toDomain(m, uid))
	}
	return list, nil
}

// ListByPathsMeta batch-queries file metadata keyed by path (all statuses included).
// For duplicate rows of one path the one with the latest updated_timestamp wins.
// Chunked (500 per IN query) to stay below SQLite's parameter limit; used to diff
// out-of-window entries in incremental sync without reading file bytes.
// ListByPathsMeta 以路径为键批量获取文件元数据（含所有状态），同一路径多行时保留
// updated_timestamp 最新的一条。每批 500 条分块查询以避开 SQLite 参数上限；用于
// 增量同步窗口外条目的比对，不读文件内容。
func (r *fileRepository) ListByPathsMeta(ctx context.Context, paths []string, vaultID, uid int64) (map[string]*domain.File, error) {
	result := make(map[string]*domain.File, len(paths))
	if len(paths) == 0 {
		return result, nil
	}

	u := r.file(uid).File
	const chunkSize = 500
	for start := 0; start < len(paths); start += chunkSize {
		end := start + chunkSize
		if end > len(paths) {
			end = len(paths)
		}
		ms, err := u.WithContext(ctx).Where(
			u.VaultID.Eq(vaultID),
			u.Path.In(paths[start:end]...),
		).Order(u.UpdatedTimestamp.Desc()).Find()
		if err != nil {
			return nil, err
		}
		for _, m := range ms {
			// 同一路径的历史重复行保留 UpdatedTimestamp 最新的一条。
			// Keep the latest metadata row for each path.
			if _, ok := result[m.Path]; !ok {
				result[m.Path] = r.toDomain(m, uid)
			}
		}
	}
	return result, nil
}

// GetByPath retrieves file by path
// GetByPath 根据路径获取文件
func (r *fileRepository) GetByPath(ctx context.Context, path string, vaultID, uid int64) (*domain.File, error) {
	u := r.file(uid).File
	m, err := u.WithContext(ctx).Where(
		u.VaultID.Eq(vaultID),
		u.Path.Eq(path),
	).First()
	if err != nil {
		return nil, err
	}
	return r.toDomain(m, uid), nil
}

// GetByPathLike retrieves file by path suffix
// GetByPathLike 根据路径后缀获取文件
func (r *fileRepository) GetByPathLike(ctx context.Context, path string, vaultID, uid int64) (*domain.File, error) {
	u := r.file(uid).File
	m, err := u.WithContext(ctx).Where(
		u.VaultID.Eq(vaultID),
		u.Path.Like("%"+path),
		u.Action.Neq("delete"),
	).First()
	if err != nil {
		return nil, err
	}
	return r.toDomain(m, uid), nil
}

// Create creates a file
// Create 创建文件
func (r *fileRepository) Create(ctx context.Context, file *domain.File, uid int64) (*domain.File, error) {
	var result *domain.File
	var createErr error

	err := r.dao.ExecuteWrite(ctx, uid, r, func(db *gorm.DB) error {
		u := r.file(uid).File
		m := r.toModel(file)

		m.UpdatedTimestamp = timex.Now().UnixMilli()
		m.CreatedAt = timex.Now()
		m.UpdatedAt = timex.Now()
		// 新建附件是新的服务端状态，必须生成新令牌。
		// A new attachment is a new server state and must mint a token.
		m.Revision = util.NewRevisionToken()

		tempSavePath := m.SavePath
		m.SavePath = "" // 不在数据库中保存路径

		createErr = u.WithContext(ctx).Create(m)
		if createErr != nil {
			return createErr
		}

		// Move file to Vault directory, fixed naming as file.dat
		// 移动文件到 Vault 目录，固定命名为 file.dat
		if tempSavePath != "" {
			folderPath := r.dao.GetFileFolderPath(uid, m.ID)
			_ = os.MkdirAll(folderPath, 0755)
			finalPath := filepath.Join(folderPath, "file.dat")

			if err := os.Rename(tempSavePath, finalPath); err != nil {
				r.dao.Logger().Error("failed to move uploaded file into place after Create, deleting orphaned row",
					zap.Int64("uid", uid),
					zap.Int64("fileId", m.ID),
					zap.String("tempSavePath", tempSavePath),
					zap.String("finalPath", finalPath),
					zap.Error(err),
				)
				// Best-effort cleanup so the DB does not silently claim the file exists // 尽力清理，避免数据库静默声称文件已存在
				if _, delErr := u.WithContext(ctx).Where(u.ID.Eq(m.ID)).Delete(); delErr != nil {
					r.dao.Logger().Error("failed to delete orphaned file row after rename failure",
						zap.Int64("uid", uid),
						zap.Int64("fileId", m.ID),
						zap.Error(delErr),
					)
				}
				return err
			}
		}

		result = r.toDomain(m, uid)
		return nil
	})

	if err != nil {
		return nil, err
	}
	return result, createErr
}

// Update updates a file
// Update 更新文件
func (r *fileRepository) Update(ctx context.Context, file *domain.File, uid int64) (*domain.File, error) {
	var result *domain.File
	var updateErr error

	err := r.dao.ExecuteWrite(ctx, uid, r, func(db *gorm.DB) error {
		u := r.file(uid).File
		m := r.toModel(file)

		m.UpdatedTimestamp = timex.Now().UnixMilli()
		m.UpdatedAt = timex.Now()
		// 正文/状态变更（含删除墓碑、恢复、重建）一律换新令牌。
		// Any content/state change (delete tombstone, restore, rebuild) mints a token.
		m.Revision = util.NewRevisionToken()

		tempSavePath := m.SavePath
		m.SavePath = "" // 不在数据库中更新路径

		// Deletion only writes a tombstone; the filled SavePath may point to a missing file.
		// 删除只写墓碑；回填的 SavePath 对应的存储文件可能已丢失，不应尝试移动。
		// Otherwise, move the provided temporary file into place and propagate any error.
		// 其他更新仍将传入的临时文件移动到标准位置，并保留落盘错误。
		if tempSavePath != "" && file.Action != domain.FileActionDelete {
			folderPath := r.dao.GetFileFolderPath(uid, m.ID)
			_ = os.MkdirAll(folderPath, 0755)
			finalPath := filepath.Join(folderPath, "file.dat")
			if err := os.Rename(tempSavePath, finalPath); err != nil {
				r.dao.Logger().Error("failed to move uploaded file into place during Update, aborting before DB write",
					zap.Int64("uid", uid),
					zap.Int64("fileId", m.ID),
					zap.String("tempSavePath", tempSavePath),
					zap.String("finalPath", finalPath),
					zap.Error(err),
				)
				// Abort before updating the DB row so it keeps pointing at the previous, // 在更新数据库行之前中止，
				// still-valid file.dat instead of silently claiming the new content landed // 使其仍指向此前有效的 file.dat，而不是静默声称新内容已落地
				return err
			}
		}

		updateErr = u.WithContext(ctx).Where(
			u.ID.Eq(m.ID),
		).Save(m)

		if updateErr != nil {
			return updateErr
		}
		result = r.toDomain(m, uid)
		return nil
	})

	if err != nil {
		return nil, err
	}
	return result, updateErr
}

// UpdateMtime updates file modification time
// UpdateMtime 更新文件修改时间
func (r *fileRepository) UpdateMtime(ctx context.Context, mtime int64, id, uid int64) error {
	return r.dao.ExecuteWrite(ctx, uid, r, func(db *gorm.DB) error {
		u := r.file(uid).File

		_, err := u.WithContext(ctx).Where(
			u.ID.Eq(id),
		).UpdateSimple(
			u.Mtime.Value(mtime),
			u.UpdatedTimestamp.Value(timex.Now().UnixMilli()),
			u.UpdatedAt.Value(timex.Now()),
		)
		return err
	})
}

// UpdateContentHashIfCurrent rewrites content_hash only while the row still carries
// expectedHash. It deliberately leaves updated_timestamp untouched so the correction
// does not push the row into another client's incremental sync window: the payload on
// disk did not change, only the hash scheme used to describe it.
// UpdateContentHashIfCurrent 仅在行内 content_hash 仍等于 expectedHash 时就地改写，
// 且刻意不刷新 updated_timestamp：磁盘载荷没有变化，只是描述它的哈希口径变了，
// 不应把该行推进其它客户端的增量同步窗口。
func (r *fileRepository) UpdateContentHashIfCurrent(ctx context.Context, id, uid int64, expectedHash, newHash string) (bool, error) {
	var affected int64
	err := r.dao.ExecuteWrite(ctx, uid, r, func(db *gorm.DB) error {
		u := r.file(uid).File

		res, err := u.WithContext(ctx).Where(
			u.ID.Eq(id),
			u.ContentHash.Eq(expectedHash),
		).UpdateSimple(
			u.ContentHash.Value(newHash),
			u.UpdatedAt.Value(timex.Now()),
		)
		if err != nil {
			return err
		}
		affected = res.RowsAffected
		return nil
	})
	if err != nil {
		return false, err
	}
	return affected > 0, nil
}

// UpdateActionMtime updates file action and modification time
// UpdateActionMtime 更新文件类型并修改时间
func (r *fileRepository) UpdateActionMtime(ctx context.Context, action domain.FileAction, mtime int64, id, uid int64) error {
	return r.dao.ExecuteWrite(ctx, uid, r, func(db *gorm.DB) error {
		u := r.file(uid).File

		_, err := u.WithContext(ctx).Where(
			u.ID.Eq(id),
		).UpdateSimple(
			u.Action.Value(string(action)),
			u.Mtime.Value(mtime),
			u.UpdatedTimestamp.Value(timex.Now().UnixMilli()),
			u.UpdatedAt.Value(timex.Now()),
		)
		return err
	})
}

// Delete physically deletes a file
// Delete 物理删除文件
func (r *fileRepository) Delete(ctx context.Context, id, uid int64) error {
	return r.dao.ExecuteWrite(ctx, uid, r, func(db *gorm.DB) error {
		u := r.file(uid).File
		_, err := u.WithContext(ctx).Where(u.ID.Eq(id)).Delete()
		if err != nil {
			return err
		}

		// Delete physical file
		// 删除物理文件
		folderPath := r.dao.GetFileFolderPath(uid, id)
		_ = r.dao.RemoveContentFolder(folderPath)

		return nil
	})
}

// PurgeContentByTime releases stored payloads of expired attachment tombstones while
// keeping the lightweight metadata row. Rows are never physically deleted here (that
// only happens when the whole vault is destroyed), so an offline device reconnecting
// after the retention period still receives the deletion and the retained content_hash
// keeps the tombstone gate working. The row keeps vault_id/path/path_hash/content_hash,
// gets rename=2 and content_purged=1, loses save_path, and its updated_timestamp is left
// untouched on purpose.
//
// PurgeContentByTime 清理已超过保留期的附件墓碑载荷，但保留轻量元数据行。这里绝不
// 物理删除数据库行（只有整个仓库被销毁时才物理删除）：离线设备在保留期之后回连时
// 仍能收到删除，保留的 content_hash 也让墓碑闸门继续生效。行内保留
// vault_id/path/path_hash/content_hash，设置 rename=2 与 content_purged=1，清空
// save_path，并刻意不刷新 updated_timestamp。
func (r *fileRepository) PurgeContentByTime(ctx context.Context, timestamp, uid int64) error {
	return r.dao.ExecuteWrite(ctx, uid, r, func(db *gorm.DB) error {
		u := r.file(uid).File

		// 只处理尚未清理正文的过期墓碑，重复执行时不会再次命中。
		// Only unpurged expired tombstones are selected, so repeated runs are no-ops.
		mList, err := u.WithContext(ctx).Where(
			u.Action.Eq(string(domain.FileActionDelete)),
			u.UpdatedTimestamp.Lt(timestamp),
			u.ContentPurged.Eq(0),
		).Select(u.ID).Find()
		if err != nil {
			return err
		}
		if len(mList) == 0 {
			return nil
		}

		ids := make([]int64, 0, len(mList))
		for _, m := range mList {
			ids = append(ids, m.ID)
		}

		if err := forEachIDChunk(ids, func(chunk []int64) error {
			_, err := u.WithContext(ctx).Where(
				u.ID.In(chunk...),
				u.ContentPurged.Eq(0),
				u.Action.Eq(string(domain.FileActionDelete)),
			).UpdateSimple(
				u.ContentPurged.Value(1),
				u.Rename.Value(2),
				u.SavePath.Value(""),
			)
			return err
		}); err != nil {
			return err
		}

		for _, id := range ids {
			folderPath := r.dao.GetFileFolderPath(uid, id)
			_ = r.dao.RemoveContentFolder(folderPath)
		}
		return nil
	})
}

// PurgeContentByTimeAll runs PurgeContentByTime for every user
// PurgeContentByTimeAll 对所有用户执行 PurgeContentByTime
func (r *fileRepository) PurgeContentByTimeAll(ctx context.Context, timestamp int64) error {
	// Get all user UIDs
	// 获取所有用户 UID
	uids, err := r.dao.GetAllUserUIDs()
	if err != nil {
		return err
	}

	// Execute cleanup user by user
	// 逐用户执行清理
	for _, uid := range uids {
		if err := r.PurgeContentByTime(ctx, timestamp, uid); err != nil {
			// 记录错误但继续处理其他用户
			continue
		}
	}
	return nil
}

// List retrieves file list by page
// List 分页获取文件列表
func (r *fileRepository) List(ctx context.Context, vaultID int64, page, pageSize int, uid int64, keyword string, isRecycle bool, sortBy string, sortOrder string) ([]*domain.File, error) {
	u := r.file(uid).File
	q := u.WithContext(ctx).Where(
		u.VaultID.Eq(vaultID),
	)

	if isRecycle {
		q = q.Where(u.Action.Eq(string(domain.FileActionDelete)), u.Rename.Eq(0), u.ContentPurged.Eq(0))
	} else {
		q = q.Where(u.Action.Neq(string(domain.FileActionDelete)))
	}

	if keyword != "" {
		q = q.Where(u.Path.Like("%" + keyword + "%"))
	}

	// Sorting
	// 排序
	var sortField field.OrderExpr
	switch sortBy {
	case "ctime":
		sortField = u.Ctime
	case "path":
		sortField = u.Path
	case "mtime":
		fallthrough
	default:
		sortField = u.Mtime
	}

	var orderExpr field.Expr
	if strings.ToLower(sortOrder) == "asc" {
		orderExpr = sortField
	} else {
		orderExpr = sortField.Desc()
	}

	orderExprs := []field.Expr{orderExpr}
	if sortBy != "path" {
		orderExprs = append(orderExprs, u.Path)
	}
	// 追加主键作为次序键，保证同值行在分页时顺序稳定、不重复不遗漏。
	// Append the primary key as a tie-breaker so rows with equal sort keys have a
	// stable order across pages (no duplicates or gaps).
	if strings.ToLower(sortOrder) == "asc" {
		orderExprs = append(orderExprs, u.ID)
	} else {
		orderExprs = append(orderExprs, u.ID.Desc())
	}

	modelList, err := q.Order(orderExprs...).
		Limit(pageSize).
		Offset(app.GetPageOffset(page, pageSize)).
		Find()

	if err != nil {
		return nil, err
	}

	var list []*domain.File
	for _, m := range modelList {
		list = append(list, r.toDomain(m, uid))
	}
	return list, nil
}

// ListCount retrieves file count
// ListCount 获取文件数量
func (r *fileRepository) ListCount(ctx context.Context, vaultID, uid int64, keyword string, isRecycle bool) (int64, error) {
	u := r.file(uid).File
	q := u.WithContext(ctx).Where(
		u.VaultID.Eq(vaultID),
	)

	if isRecycle {
		q = q.Where(u.Action.Eq(string(domain.FileActionDelete)), u.Rename.Eq(0), u.ContentPurged.Eq(0))
	} else {
		q = q.Where(u.Action.Neq(string(domain.FileActionDelete)))
	}

	if keyword != "" {
		q = q.Where(u.Path.Like("%" + keyword + "%"))
	}

	count, err := q.Count()
	if err != nil {
		return 0, err
	}

	return count, nil
}

// ListByUpdatedTimestamp retrieves file list by updated timestamp
// ListByUpdatedTimestamp 根据更新时间戳获取文件列表
func (r *fileRepository) ListByUpdatedTimestamp(ctx context.Context, timestamp, vaultID, uid int64) ([]*domain.File, error) {
	return r.ListByUpdatedTimestampPage(ctx, timestamp, vaultID, uid, 0, 0)
}

// ListByUpdatedTimestampPage retrieves file list by updated timestamp by page
// ListByUpdatedTimestampPage 根据更新时间戳分页获取文件列表
func (r *fileRepository) ListByUpdatedTimestampPage(ctx context.Context, timestamp, vaultID, uid int64, offset, limit int) ([]*domain.File, error) {
	u := r.file(uid).File
	query := u.WithContext(ctx).Where(
		u.VaultID.Eq(vaultID),
		u.UpdatedTimestamp.Gt(timestamp),
	).Order(u.UpdatedTimestamp.Desc(), u.ID.Desc())

	var mList []*model.File
	var err error
	if limit > 0 {
		mList, _, err = query.FindByPage(offset, limit)
	} else {
		mList, err = query.Find()
	}

	if err != nil {
		return nil, err
	}

	var list []*domain.File
	for _, m := range mList {
		list = append(list, r.toDomain(m, uid))
	}
	return list, nil
}

// ListLiveByIDBefore retrieves live files (excluding deleted) ordered by id desc using a
// keyset cursor: only rows with id < beforeID are returned (beforeID <= 0 starts from the
// largest id). This keeps long backup walks from skipping unmodified resources when rows
// already read are removed or sort fields change between pages.
// ListLiveByIDBefore 按主键降序读取存活附件（排除删除），只返回 id < beforeID 的行
// （beforeID <= 0 时从最大 id 开始）。用于备份长遍历，页间已读行被移除或排序字段变化
// 都不会漏读未变资源。
func (r *fileRepository) ListLiveByIDBefore(ctx context.Context, vaultID, uid, beforeID int64, limit int) ([]*domain.File, error) {
	u := r.file(uid).File
	q := u.WithContext(ctx).Where(
		u.VaultID.Eq(vaultID),
		u.Action.Neq(string(domain.FileActionDelete)),
	)
	if beforeID > 0 {
		q = q.Where(u.ID.Lt(beforeID))
	}
	if limit > 0 {
		q = q.Limit(limit)
	}
	mList, err := q.Order(u.ID.Desc()).Find()
	if err != nil {
		return nil, err
	}

	var list []*domain.File
	for _, m := range mList {
		list = append(list, r.toDomain(m, uid))
	}
	return list, nil
}

// ListUpdatedByIDBefore retrieves files updated after timestamp (including delete
// tombstones) ordered by id desc using a keyset cursor: only rows with id < beforeID are
// returned (beforeID <= 0 starts from the largest id).
// ListUpdatedByIDBefore 按主键降序读取 updated_timestamp > timestamp 的附件（含删除墓碑），
// 只返回 id < beforeID 的行（beforeID <= 0 时从最大 id 开始）。
func (r *fileRepository) ListUpdatedByIDBefore(ctx context.Context, timestamp, vaultID, uid, beforeID int64, limit int) ([]*domain.File, error) {
	u := r.file(uid).File
	q := u.WithContext(ctx).Where(
		u.VaultID.Eq(vaultID),
		u.UpdatedTimestamp.Gt(timestamp),
	)
	if beforeID > 0 {
		q = q.Where(u.ID.Lt(beforeID))
	}
	if limit > 0 {
		q = q.Limit(limit)
	}
	mList, err := q.Order(u.ID.Desc()).Find()
	if err != nil {
		return nil, err
	}

	var list []*domain.File
	for _, m := range mList {
		list = append(list, r.toDomain(m, uid))
	}
	return list, nil
}

// ListByMtime retrieves file list by modification timestamp
// ListByMtime 根据修改时间戳获取文件列表
func (r *fileRepository) ListByMtime(ctx context.Context, timestamp, vaultID, uid int64) ([]*domain.File, error) {
	u := r.file(uid).File
	mList, err := u.WithContext(ctx).Where(
		u.VaultID.Eq(vaultID),
		u.Mtime.Gt(timestamp),
	).Order(u.UpdatedTimestamp.Desc()).
		Find()

	if err != nil {
		return nil, err
	}

	var list []*domain.File
	for _, m := range mList {
		list = append(list, r.toDomain(m, uid))
	}
	return list, nil
}

// CountSizeSum retrieves total file count and size sum
// CountSizeSum 获取文件数量和大小总和
func (r *fileRepository) CountSizeSum(ctx context.Context, vaultID, uid int64) (*domain.CountSizeResult, error) {
	u := r.file(uid).File

	result := &struct {
		Size  int64
		Count int64
	}{}

	err := u.WithContext(ctx).Select(u.Size.Sum().As("size"), u.Size.Count().As("count")).Where(
		u.VaultID.Eq(vaultID),
		u.Action.Neq("delete"),
		u.Rename.Eq(0),
	).Scan(result)

	if err != nil {
		return nil, err
	}

	return &domain.CountSizeResult{
		Count: result.Count,
		Size:  result.Size,
	}, nil
}

// ListByFID retrieves file list by folder ID
// ListByFID 根据文件夹ID获取文件列表
func (r *fileRepository) ListByFID(ctx context.Context, fid, vaultID, uid int64, page, pageSize int, sortBy, sortOrder string) ([]*domain.File, error) {
	u := r.file(uid).File
	q := u.WithContext(ctx).Where(
		u.VaultID.Eq(vaultID),
		u.FID.Eq(fid),
		u.Action.Neq(string(domain.FileActionDelete)),
	)

	// Build order clause
	// 构建排序语句
	orderClause := buildFileOrderClause(sortBy, sortOrder)

	var modelList []*model.File
	err := q.UnderlyingDB().
		Order(orderClause).
		Limit(pageSize).
		Offset(app.GetPageOffset(page, pageSize)).
		Find(&modelList).Error

	if err != nil {
		return nil, err
	}

	var list []*domain.File
	for _, m := range modelList {
		list = append(list, r.toDomain(m, uid))
	}
	return list, nil
}

// ListByFIDCount retrieves file count by folder ID
// ListByFIDCount 根据文件夹ID获取文件数量
func (r *fileRepository) ListByFIDCount(ctx context.Context, fid, vaultID, uid int64) (int64, error) {
	u := r.file(uid).File
	q := u.WithContext(ctx).Where(
		u.VaultID.Eq(vaultID),
		u.FID.Eq(fid),
		u.Action.Neq(string(domain.FileActionDelete)),
	)

	return q.Count()
}

func (r *fileRepository) ListByFIDs(ctx context.Context, fids []int64, vaultID, uid int64, page, pageSize int, sortBy, sortOrder string) ([]*domain.File, error) {
	u := r.file(uid).File
	q := u.WithContext(ctx).Where(
		u.VaultID.Eq(vaultID),
		u.FID.In(fids...),
		u.Action.Neq(string(domain.FileActionDelete)),
	)

	orderClause := buildFileOrderClause(sortBy, sortOrder)

	var modelList []*model.File
	err := q.UnderlyingDB().
		Order(orderClause).
		Limit(pageSize).
		Offset(app.GetPageOffset(page, pageSize)).
		Find(&modelList).Error

	if err != nil {
		return nil, err
	}

	var list []*domain.File
	for _, m := range modelList {
		list = append(list, r.toDomain(m, uid))
	}
	return list, nil
}

func (r *fileRepository) ListByFIDsCount(ctx context.Context, fids []int64, vaultID, uid int64) (int64, error) {
	u := r.file(uid).File
	q := u.WithContext(ctx).Where(
		u.VaultID.Eq(vaultID),
		u.FID.In(fids...),
		u.Action.Neq(string(domain.FileActionDelete)),
	)

	return q.Count()
}

// CountByFIDs 按文件夹 ID 分组统计文件数量，一次查询取回所有传入 fid 的计数
// （用于替代对每个文件夹单独调用 ListByFIDCount 造成的 N+1）
// CountByFIDs groups by folder ID and returns file counts for all given fids in a single
// query (replaces calling ListByFIDCount once per folder, which is N+1).
func (r *fileRepository) CountByFIDs(ctx context.Context, fids []int64, vaultID, uid int64) (map[int64]int64, error) {
	result := make(map[int64]int64, len(fids))
	if len(fids) == 0 {
		return result, nil
	}

	u := r.file(uid).File
	// 显式 column tag，原因同 noteRepository.CountByFIDs：GORM 默认命名转换会把 "FID"
	// 猜成 "f_id" 而非实际列名 "fid"，导致 Scan 后 FID 读成 0。
	var rows []struct {
		FID   int64 `gorm:"column:fid"`
		Count int64 `gorm:"column:count"`
	}
	err := u.WithContext(ctx).Select(u.FID, u.FID.Count().As("count")).Where(
		u.VaultID.Eq(vaultID),
		u.FID.In(fids...),
		u.Action.Neq(string(domain.FileActionDelete)),
	).Group(u.FID).Scan(&rows)

	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		result[row.FID] = row.Count
	}
	return result, nil
}

// ListByIDs retrieves file list by ID list
// ListByIDs 根据ID列表获取文件列表
func (r *fileRepository) ListByIDs(ctx context.Context, ids []int64, uid int64) ([]*domain.File, error) {
	if len(ids) == 0 {
		return []*domain.File{}, nil
	}
	u := r.file(uid).File
	ms, err := u.WithContext(ctx).Where(u.ID.In(ids...)).Find()
	if err != nil {
		return nil, err
	}
	var res []*domain.File
	for _, m := range ms {
		res = append(res, r.toDomain(m, uid))
	}
	return res, nil
}

// RecycleClear cleans up the recycle bin
// RecycleClear 清理回收站
func (r *fileRepository) RecycleClear(ctx context.Context, path, pathHash string, vaultID, uid int64) error {
	return r.dao.ExecuteWrite(ctx, uid, r, func(db *gorm.DB) error {
		u := r.file(uid).File
		build := func() query.IFileDo {
			q := u.WithContext(ctx).Where(u.VaultID.Eq(vaultID), u.Action.Eq(string(domain.FileActionDelete)), u.Rename.Eq(0), u.ContentPurged.Eq(0))
			if path != "" {
				q = q.Where(u.Path.Eq(path))
			}
			if pathHash != "" {
				q = q.Where(u.PathHash.Eq(pathHash))
			}
			return q
		}

		if path == "" && pathHash != "" {
			if err := requireUnambiguousPath(build().UnderlyingDB()); err != nil {
				return err
			}
		}

		list, err := build().Select(u.ID).Find()
		if err != nil {
			return err
		}

		// 手动清空回收站 = 永久删除：释放磁盘载荷并标记不恢复，同时保留墓碑行
		// 与 content_hash，供离线设备增量同步收到删除且不复活。
		// Manual recycle-clear means permanent deletion: release the payload and mark it
		// unrecoverable, while keeping the tombstone row and content_hash so offline
		// devices still get the delete and cannot resurrect it.
		if _, err := build().UpdateSimple(
			u.Rename.Value(2),
			u.ContentPurged.Value(1),
			u.SavePath.Value(""),
			u.UpdatedTimestamp.Value(timex.Now().UnixMilli()),
			u.UpdatedAt.Value(timex.Now()),
			// 手动清空回收站改变墓碑可见状态，也要换新令牌。
			// A manual recycle clear changes the tombstone's visible state and mints a token.
			u.Revision.Value(util.NewRevisionToken()),
		); err != nil {
			return err
		}

		for _, m := range list {
			folderPath := r.dao.GetFileFolderPath(uid, m.ID)
			_ = r.dao.RemoveContentFolder(folderPath)
		}
		return nil
	})
}

// UpdateFID 仅更新文件的文件夹关联 ID，不更新 updated_timestamp
// 用于 SyncResourceFID 内部整理，避免污染增量同步时间戳
// Only updates the folder ID (FID) without touching updated_timestamp
// Used by SyncResourceFID to avoid polluting incremental sync timestamps
func (r *fileRepository) UpdateFID(ctx context.Context, id, fid, uid int64) error {
	return r.dao.ExecuteWrite(ctx, uid, r, func(db *gorm.DB) error {
		u := r.file(uid).File
		_, err := u.WithContext(ctx).Where(u.ID.Eq(id)).UpdateSimple(u.FID.Value(fid))
		return err
	})
}

// Ensure fileRepository implements domain.FileRepository interface
// 确保 fileRepository 实现了 domain.FileRepository 接口
var _ domain.FileRepository = (*fileRepository)(nil)

func (r *fileRepository) ListByPathPrefix(ctx context.Context, pathPrefix string, vaultID, uid int64) ([]*domain.File, error) {
	u := r.file(uid).File
	// Use LIKE 'prefix/%'
	// 使用 LIKE 'prefix/%'
	pattern := pathPrefix + "/%"
	ms, err := u.WithContext(ctx).Where(
		u.VaultID.Eq(vaultID),
		u.Path.Like(pattern),
		u.Action.Neq(string(domain.FileActionDelete)),
	).Find()
	if err != nil {
		return nil, err
	}
	var res []*domain.File
	for _, m := range ms {
		if !isPathWithinPrefix(m.Path, pathPrefix) {
			continue
		}
		res = append(res, r.toDomain(m, uid))
	}
	return res, nil
}

// buildFileOrderClause builds file order clause
// buildFileOrderClause 构建文件排序语句
func buildFileOrderClause(sortBy, sortOrder string) string {
	// 默认值
	if sortBy == "" {
		sortBy = "mtime"
	}
	if sortOrder == "" {
		sortOrder = "desc"
	}

	// 验证排序方向
	if sortOrder != "asc" && sortOrder != "desc" {
		sortOrder = "desc"
	}

	// Map sort field
	// 映射排序字段
	var field string
	switch sortBy {
	case "ctime":
		field = "ctime"
	case "path":
		field = "path"
	case "mtime":
		fallthrough
	default:
		field = "mtime"
	}

	return field + " " + sortOrder
}

// DeleteByVaultID physically deletes all files in a vault
// DeleteByVaultID 物理删除仓库下的所有文件
func (r *fileRepository) DeleteByVaultID(ctx context.Context, vaultID, uid int64) error {
	return r.dao.ExecuteWrite(ctx, uid, r, func(db *gorm.DB) error {
		u := r.file(uid).File

		// 查找该仓库下的所有文件 ID
		files, err := u.WithContext(ctx).Where(u.VaultID.Eq(vaultID)).Select(u.ID).Find()
		if err != nil {
			return err
		}

		if len(files) == 0 {
			return nil
		}

		var ids []int64
		for _, f := range files {
			ids = append(ids, f.ID)
		}

		// 从数据库删除
		_, err = u.WithContext(ctx).Where(u.VaultID.Eq(vaultID)).Delete()
		if err != nil {
			return err
		}

		// 删除物理文件夹
		for _, id := range ids {
			folderPath := r.dao.GetFileFolderPath(uid, id)
			_ = r.dao.RemoveContentFolder(folderPath)
		}

		return nil
	})
}

// GetByPathHashAndPath restricts the hash lookup to the requested path.
// GetByPathHashAndPath 将哈希查询限定到请求路径，保留原有状态与墓碑语义。
func (r *fileRepository) GetByPathHashAndPath(ctx context.Context, pathHash, path string, vaultID, uid int64) (*domain.File, error) {
	if path == "" {
		return r.GetByPathHash(ctx, pathHash, vaultID, uid)
	}
	u := r.file(uid).File
	var m model.File
	err := u.WithContext(ctx).Where(
		u.VaultID.Eq(vaultID),
		u.PathHash.Eq(pathHash),
		u.Path.Eq(path),
	).UnderlyingDB().
		Order("CASE WHEN action = 'delete' THEN 1 ELSE 0 END ASC, id DESC").
		First(&m).Error
	if err != nil {
		return nil, err
	}
	return r.toDomain(&m, uid), nil
}

// ListByPathHashAndPath restricts the hash lookup to the requested path.
// ListByPathHashAndPath 将哈希查询限定到请求路径，保留原有状态与墓碑语义。
func (r *fileRepository) ListByPathHashAndPath(ctx context.Context, pathHash, path string, vaultID, uid int64) ([]*domain.File, error) {
	u := r.file(uid).File
	mList, err := u.WithContext(ctx).Where(
		u.VaultID.Eq(vaultID),
		u.PathHash.Eq(pathHash),
		u.Path.Eq(path),
	).Find()
	if err != nil {
		return nil, err
	}
	var list []*domain.File
	for _, m := range mList {
		list = append(list, r.toDomain(m, uid))
	}
	return list, nil
}

// UpdateIfRevision applies a file update only when the row still carries
// expectedRevision. It returns false (and moves no payload) when another device
// changed the row between the caller's precheck and this write.
// UpdateIfRevision 仅在行仍携带 expectedRevision 时应用附件更新；另一设备在预检与本次写入之间
// 改过该行时返回 false，且不搬移任何载荷。
func (r *fileRepository) UpdateIfRevision(ctx context.Context, file *domain.File, expectedRevision string, uid int64) (bool, error) {
	updated := false
	var updateErr error
	var tempSavePath string
	var finalPath string
	var newRevision string
	var newUpdatedTimestamp int64

	err := r.dao.ExecuteWrite(ctx, uid, r, func(db *gorm.DB) error {
		// 事务里用 query.Use(tx) 自行构造查询对象，不再走 r.file(uid) 的
		// QueryWithOnceInit，所以先显式触发一次建表初始化，避免首次使用时表不存在。
		// The transaction builds its own query object from the tx, bypassing the
		// QueryWithOnceInit path in r.file(uid); trigger that init explicitly first.
		_ = r.file(uid)
		// 写队列只保证同一库的写操作串行投递，本身不开事务。CAS 的 Updates 是
		// auto-commit，若随后 os.Rename 失败，数据库无法回滚，库盘就会不一致。
		// 因此这里显式开一个真实事务，把 Updates 与 os.Rename 绑在同一次提交里：
		// Rename 失败返回错误触发 ROLLBACK，行保留旧 revision 与旧 content_hash。
		// The write queue only serialises dispatch; it does not open a transaction.
		// The CAS Updates would auto-commit, so a failing os.Rename could not roll the
		// row back. Wrap both in a real transaction: a rename error triggers ROLLBACK
		// and the row keeps its previous revision and content_hash.
		return db.Transaction(func(tx *gorm.DB) error {
			u := query.Use(tx).File
			m := r.toModel(file)

			m.UpdatedTimestamp = timex.Now().UnixMilli()
			m.UpdatedAt = timex.Now()
			m.Revision = util.NewRevisionToken()

			tempSavePath = m.SavePath
			m.SavePath = ""

			// CAS 先行：数据库是唯一真相。行已被另一设备改动时直接返回 false，
			// 绝不动磁盘上现有的 file.dat（否则冲突会破坏仍然有效的旧附件）。
			// CAS first: the row is the source of truth. When another device already
			// changed it, return false without touching the existing file.dat, which
			// would otherwise destroy the still-valid previous payload.
			res, err := u.WithContext(ctx).Where(
				u.ID.Eq(m.ID),
				u.Revision.Eq(expectedRevision),
			).Select(
				u.ID,
				u.VaultID,
				u.Action,
				u.FID,
				u.Path,
				u.PathHash,
				u.ContentHash,
				u.SavePath,
				u.Rename,
				u.ContentPurged,
				u.Size,
				u.Ctime,
				u.Mtime,
				u.UpdatedTimestamp,
				u.UpdatedAt,
				u.Revision,
			).Updates(m)
			if err != nil {
				updateErr = err
				return err
			}
			if res.RowsAffected == 0 {
				// 冲突：磁盘保持原样，临时文件由调用方清理。事务正常结束（没有写入）。
				// Conflict: the disk stays untouched; the caller cleans the temp file.
				// The transaction ends normally with no write.
				return nil
			}

			// 行已确认属于本次提交，才把临时文件搬进正式位置。搬移失败必须回滚事务，
			// 让数据库保持旧内容哈希与旧令牌，而不是声称新内容已落地。
			// Only after the row is proven ours do we move the temp payload into place.
			// A move failure rolls the transaction back so the row keeps the old hash.
			if tempSavePath != "" && file.Action != domain.FileActionDelete {
				folderPath := r.dao.GetFileFolderPath(uid, m.ID)
				_ = os.MkdirAll(folderPath, 0755)
				finalPath = filepath.Join(folderPath, "file.dat")
				if moveErr := os.Rename(tempSavePath, finalPath); moveErr != nil {
					r.dao.Logger().Error("failed to move uploaded file into place during UpdateIfRevision, rolling back",
						zap.Int64("uid", uid),
						zap.Int64("fileId", m.ID),
						zap.String("tempSavePath", tempSavePath),
						zap.String("finalPath", finalPath),
						zap.Error(moveErr),
					)
					updateErr = moveErr
					return moveErr
				}
			}

			updated = true
			newRevision = m.Revision
			newUpdatedTimestamp = m.UpdatedTimestamp
			return nil
		})
	})

	if err != nil {
		return false, err
	}
	// 只有事务真正提交成功后才把新令牌回写到入参，提交失败时调用方看到的仍是旧状态。
	// Only reflect the new token on the caller's struct after the transaction commits;
	// a failed commit must leave it on the previous state.
	if updated {
		file.Revision = newRevision
		file.UpdatedTimestamp = newUpdatedTimestamp
	}
	return updated, updateErr
}
