package dao

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/haierkeys/fast-note-sync-service/internal/domain"
	"github.com/haierkeys/fast-note-sync-service/internal/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const nativeDirModelKey = "NativeDirectory"

// nativeDirRepository implements domain.NativeDirRepository on the main DB.
// nativeDirRepository 在主库上实现 domain.NativeDirRepository。
type nativeDirRepository struct {
	dao *Dao
}

// NewNativeDirRepository creates the native-directory repository.
// NewNativeDirRepository 创建本地目录仓库。
func NewNativeDirRepository(dao *Dao) domain.NativeDirRepository {
	return &nativeDirRepository{dao: dao}
}

func init() {
	RegisterModel(ModelConfig{
		Name:     nativeDirModelKey,
		IsMainDB: true,
	})
}

// GetKey implements daoDBCustomKey. Native-directory rows always live in the main
// database, so the write-queue key is the empty main-DB key.
// GetKey 实现 daoDBCustomKey。本地目录数据固定在主库，因此写队列 key 为空（主库）。
func (r *nativeDirRepository) GetKey(uid int64) string { return "" }

// ensureDB lazily migrates the four tables once (Dao caches successful model
// migrations) and returns the main DB handle.
// ensureDB 惰性迁移四张表（Dao 缓存成功的模型迁移），返回主库句柄。
func (r *nativeDirRepository) ensureDB(ctx context.Context) (*gorm.DB, error) {
	if err := r.dao.AutoMigrate(0, nativeDirModelKey); err != nil {
		return nil, err
	}
	db := r.dao.ResolveDB()
	if db == nil {
		return nil, errors.New("native directory: main database is nil")
	}
	return db.WithContext(ctx), nil
}

func (r *nativeDirRepository) read(ctx context.Context, fn func(*gorm.DB) error) error {
	db, err := r.ensureDB(ctx)
	if err != nil {
		return err
	}
	return fn(db)
}

func (r *nativeDirRepository) write(ctx context.Context, fn func(*gorm.DB) error) error {
	if _, err := r.ensureDB(ctx); err != nil {
		return err
	}
	return r.dao.ExecuteWrite(ctx, 0, r, fn)
}

// ---------------- conversions ----------------

func nativeDirMappingToDomain(m *model.NativeDirMapping, excludePatterns []string) *domain.NativeDirMapping {
	if m == nil {
		return nil
	}
	return &domain.NativeDirMapping{
		ID:              m.ID,
		Name:            m.Name,
		UID:             m.UID,
		VaultID:         m.VaultID,
		VaultName:       m.VaultName,
		RootPath:        m.RootPath,
		RelativePath:    m.RelativePath,
		Path:            m.Path,
		Mode:            m.Mode,
		IncludeNotes:    m.IncludeNotes,
		IncludeFiles:    m.IncludeFiles,
		IncludeFolders:  m.IncludeFolders,
		IncludeSettings: m.IncludeSettings,
		ExcludePatterns: excludePatterns,
		Enabled:         m.Enabled,
		Initialized:     m.Initialized,
		Status:          m.Status,
		LastScanAt:      m.LastScanAt,
		LastSyncAt:      m.LastSyncAt,
		LastError:       m.LastError,
		CreatedAt:       m.CreatedAt,
		UpdatedAt:       m.UpdatedAt,
	}
}

func (r *nativeDirRepository) mappingFromModel(m *model.NativeDirMapping) *domain.NativeDirMapping {
	return nativeDirMappingToDomain(m, decodeStringList(m.ExcludePatterns))
}

func nativeDirMappingToModel(d *domain.NativeDirMapping) *model.NativeDirMapping {
	return &model.NativeDirMapping{
		ID:              d.ID,
		Name:            d.Name,
		UID:             d.UID,
		VaultID:         d.VaultID,
		VaultName:       d.VaultName,
		RootPath:        d.RootPath,
		RelativePath:    d.RelativePath,
		Path:            d.Path,
		Mode:            d.Mode,
		IncludeNotes:    d.IncludeNotes,
		IncludeFiles:    d.IncludeFiles,
		IncludeFolders:  d.IncludeFolders,
		IncludeSettings: d.IncludeSettings,
		ExcludePatterns: encodeStringList(d.ExcludePatterns),
		Enabled:         d.Enabled,
		Initialized:     d.Initialized,
		Status:          d.Status,
		LastScanAt:      d.LastScanAt,
		LastSyncAt:      d.LastSyncAt,
		LastError:       d.LastError,
	}
}

func nativeDirItemToDomain(m *model.NativeDirItem) *domain.NativeDirItem {
	return &domain.NativeDirItem{
		ID:             m.ID,
		MappingID:      m.MappingID,
		Path:           m.Path,
		PathHash:       m.PathHash,
		Kind:           m.Kind,
		ResourceID:     m.ResourceID,
		BaseHash:       m.BaseHash,
		ServerHash:     m.ServerHash,
		ServerRevision: m.ServerRevision,
		LocalHash:      m.LocalHash,
		LocalMtime:     m.LocalMtime,
		LocalSize:      m.LocalSize,
		ServerMtime:    m.ServerMtime,
		State:          m.State,
		CreatedAt:      m.CreatedAt,
		UpdatedAt:      m.UpdatedAt,
	}
}

func nativeDirItemToModel(d *domain.NativeDirItem) *model.NativeDirItem {
	return &model.NativeDirItem{
		ID:             d.ID,
		MappingID:      d.MappingID,
		Path:           d.Path,
		PathHash:       d.PathHash,
		Kind:           d.Kind,
		ResourceID:     d.ResourceID,
		BaseHash:       d.BaseHash,
		ServerHash:     d.ServerHash,
		ServerRevision: d.ServerRevision,
		LocalHash:      d.LocalHash,
		LocalMtime:     d.LocalMtime,
		LocalSize:      d.LocalSize,
		ServerMtime:    d.ServerMtime,
		State:          d.State,
	}
}

func nativeDirTaskToDomain(m *model.NativeDirTask) *domain.NativeDirTask {
	return &domain.NativeDirTask{
		ID:        m.ID,
		MappingID: m.MappingID,
		Kind:      m.Kind,
		Path:      m.Path,
		State:     m.State,
		Attempts:  m.Attempts,
		LastError: m.LastError,
		CreatedAt: m.CreatedAt,
		UpdatedAt: m.UpdatedAt,
	}
}

func nativeDirConflictToDomain(m *model.NativeDirConflict) *domain.NativeDirConflict {
	return &domain.NativeDirConflict{
		ID:             m.ID,
		MappingID:      m.MappingID,
		Path:           m.Path,
		Kind:           m.Kind,
		Reason:         m.Reason,
		LocalHash:      m.LocalHash,
		ServerHash:     m.ServerHash,
		ServerRevision: m.ServerRevision,
		BaseHash:       m.BaseHash,
		LocalPath:      m.LocalPath,
		State:          m.State,
		Resolution:     m.Resolution,
		CreatedAt:      m.CreatedAt,
		UpdatedAt:      m.UpdatedAt,
	}
}

func nativeDirConflictToModel(d *domain.NativeDirConflict) *model.NativeDirConflict {
	return &model.NativeDirConflict{
		ID:             d.ID,
		MappingID:      d.MappingID,
		Path:           d.Path,
		Kind:           d.Kind,
		Reason:         d.Reason,
		LocalHash:      d.LocalHash,
		ServerHash:     d.ServerHash,
		ServerRevision: d.ServerRevision,
		BaseHash:       d.BaseHash,
		LocalPath:      d.LocalPath,
		State:          d.State,
		Resolution:     d.Resolution,
	}
}

// ---------------- mappings ----------------

func (r *nativeDirRepository) ListMappings(ctx context.Context) ([]*domain.NativeDirMapping, error) {
	var out []*domain.NativeDirMapping
	err := r.read(ctx, func(db *gorm.DB) error {
		var rows []model.NativeDirMapping
		if err := db.Order("id ASC").Find(&rows).Error; err != nil {
			return err
		}
		for i := range rows {
			out = append(out, r.mappingFromModel(&rows[i]))
		}
		return nil
	})
	return out, err
}

func (r *nativeDirRepository) GetMapping(ctx context.Context, id uint64) (*domain.NativeDirMapping, error) {
	var out *domain.NativeDirMapping
	err := r.read(ctx, func(db *gorm.DB) error {
		var row model.NativeDirMapping
		if err := db.Where("id = ?", id).First(&row).Error; err != nil {
			return err
		}
		out = r.mappingFromModel(&row)
		return nil
	})
	return out, err
}

func (r *nativeDirRepository) GetMappingByPath(ctx context.Context, path string) (*domain.NativeDirMapping, error) {
	var out *domain.NativeDirMapping
	err := r.read(ctx, func(db *gorm.DB) error {
		var row model.NativeDirMapping
		if err := db.Where("path = ?", path).First(&row).Error; err != nil {
			return err
		}
		out = r.mappingFromModel(&row)
		return nil
	})
	return out, err
}

func (r *nativeDirRepository) CreateMapping(ctx context.Context, m *domain.NativeDirMapping) error {
	return r.write(ctx, func(db *gorm.DB) error {
		row := nativeDirMappingToModel(m)
		row.ID = 0
		if err := db.Create(row).Error; err != nil {
			return err
		}
		m.ID = row.ID
		m.CreatedAt = row.CreatedAt
		m.UpdatedAt = row.UpdatedAt
		return nil
	})
}

func (r *nativeDirRepository) UpdateMapping(ctx context.Context, m *domain.NativeDirMapping) error {
	return r.write(ctx, func(db *gorm.DB) error {
		row := nativeDirMappingToModel(m)
		return db.Model(&model.NativeDirMapping{}).Where("id = ?", m.ID).Updates(map[string]any{
			"name":             row.Name,
			"uid":              row.UID,
			"vault_id":         row.VaultID,
			"vault_name":       row.VaultName,
			"root_path":        row.RootPath,
			"relative_path":    row.RelativePath,
			"path":             row.Path,
			"mode":             row.Mode,
			"include_notes":    row.IncludeNotes,
			"include_files":    row.IncludeFiles,
			"include_folders":  row.IncludeFolders,
			"include_settings": row.IncludeSettings,
			"exclude_patterns": row.ExcludePatterns,
			"enabled":          row.Enabled,
			"initialized":      row.Initialized,
			"status":           row.Status,
			"last_scan_at":     row.LastScanAt,
			"last_sync_at":     row.LastSyncAt,
			"last_error":       row.LastError,
			"updated_at":       time.Now(),
		}).Error
	})
}

func (r *nativeDirRepository) DeleteMapping(ctx context.Context, id uint64) error {
	return r.write(ctx, func(db *gorm.DB) error {
		return db.Where("id = ?", id).Delete(&model.NativeDirMapping{}).Error
	})
}

// ---------------- items ----------------

func (r *nativeDirRepository) ListItems(ctx context.Context, mappingID uint64) ([]*domain.NativeDirItem, error) {
	var out []*domain.NativeDirItem
	err := r.read(ctx, func(db *gorm.DB) error {
		var rows []model.NativeDirItem
		if err := db.Where("mapping_id = ?", mappingID).Find(&rows).Error; err != nil {
			return err
		}
		for i := range rows {
			out = append(out, nativeDirItemToDomain(&rows[i]))
		}
		return nil
	})
	return out, err
}

func (r *nativeDirRepository) GetItem(ctx context.Context, mappingID uint64, path string) (*domain.NativeDirItem, error) {
	var out *domain.NativeDirItem
	err := r.read(ctx, func(db *gorm.DB) error {
		var row model.NativeDirItem
		if err := db.Where("mapping_id = ? AND path = ?", mappingID, path).First(&row).Error; err != nil {
			return err
		}
		out = nativeDirItemToDomain(&row)
		return nil
	})
	return out, err
}

func (r *nativeDirRepository) UpsertItem(ctx context.Context, item *domain.NativeDirItem) error {
	return r.write(ctx, func(db *gorm.DB) error {
		row := nativeDirItemToModel(item)
		row.ID = 0
		return db.Clauses(clause.OnConflict{
			Columns: []clause.Column{{Name: "mapping_id"}, {Name: "path"}},
			DoUpdates: clause.AssignmentColumns([]string{
				"path_hash", "kind", "resource_id", "base_hash", "server_hash",
				"server_revision", "local_hash", "local_mtime", "local_size",
				"server_mtime", "state", "updated_at",
			}),
		}).Create(row).Error
	})
}

func (r *nativeDirRepository) DeleteItem(ctx context.Context, mappingID uint64, path string) error {
	return r.write(ctx, func(db *gorm.DB) error {
		return db.Where("mapping_id = ? AND path = ?", mappingID, path).Delete(&model.NativeDirItem{}).Error
	})
}

func (r *nativeDirRepository) DeleteItems(ctx context.Context, mappingID uint64) error {
	return r.write(ctx, func(db *gorm.DB) error {
		return db.Where("mapping_id = ?", mappingID).Delete(&model.NativeDirItem{}).Error
	})
}

func (r *nativeDirRepository) CountSyncedItemsByKind(ctx context.Context, mappingID uint64) (*domain.NativeDirSyncedCounts, error) {
	out := &domain.NativeDirSyncedCounts{}
	err := r.read(ctx, func(db *gorm.DB) error {
		var rows []struct {
			Kind  string
			Count int64
		}
		if err := db.Model(&model.NativeDirItem{}).
			Select("kind, COUNT(*) AS count").
			Where("mapping_id = ? AND state = ?", mappingID, domain.NativeDirItemStateSynced).
			Group("kind").
			Scan(&rows).Error; err != nil {
			return err
		}
		for _, row := range rows {
			switch row.Kind {
			case domain.NativeDirKindNote:
				out.Notes = row.Count
			case domain.NativeDirKindFile:
				out.Files = row.Count
			case domain.NativeDirKindFolder:
				out.Folders = row.Count
			case domain.NativeDirKindSetting:
				out.Settings = row.Count
			}
		}
		return nil
	})
	return out, err
}

// ---------------- tasks ----------------

func (r *nativeDirRepository) CreateTask(ctx context.Context, task *domain.NativeDirTask) error {
	return r.write(ctx, func(db *gorm.DB) error {
		row := &model.NativeDirTask{
			MappingID: task.MappingID,
			Kind:      task.Kind,
			Path:      task.Path,
			State:     task.State,
			Attempts:  task.Attempts,
			LastError: task.LastError,
		}
		if row.State == "" {
			row.State = model.NativeDirTaskStatePending
		}
		if err := db.Create(row).Error; err != nil {
			return err
		}
		task.ID = row.ID
		task.CreatedAt = row.CreatedAt
		task.UpdatedAt = row.UpdatedAt
		return nil
	})
}

func (r *nativeDirRepository) UpdateTask(ctx context.Context, task *domain.NativeDirTask) error {
	return r.write(ctx, func(db *gorm.DB) error {
		return db.Model(&model.NativeDirTask{}).Where("id = ?", task.ID).Updates(map[string]any{
			"state":      task.State,
			"attempts":   task.Attempts,
			"last_error": task.LastError,
			"updated_at": time.Now(),
		}).Error
	})
}

// ClaimPendingTask atomically moves the oldest pending task to running. The
// conditional update rechecks the pending state, so two workers can never claim
// the same row even on databases without row locking.
// ClaimPendingTask 原子地取最旧的 pending 任务并置为 running；条件更新会复核
// pending 状态，即使数据库没有行锁，两个 worker 也不会领到同一行。
func (r *nativeDirRepository) ClaimPendingTask(ctx context.Context) (*domain.NativeDirTask, error) {
	var claimed *domain.NativeDirTask
	err := r.write(ctx, func(db *gorm.DB) error {
		for attempt := 0; attempt < 4; attempt++ {
			var row model.NativeDirTask
			err := db.Where("state = ?", model.NativeDirTaskStatePending).Order("id ASC").First(&row).Error
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil
			}
			if err != nil {
				return err
			}
			res := db.Model(&model.NativeDirTask{}).
				Where("id = ? AND state = ?", row.ID, model.NativeDirTaskStatePending).
				Updates(map[string]any{
					"state":      model.NativeDirTaskStateRunning,
					"attempts":   row.Attempts + 1,
					"updated_at": time.Now(),
				})
			if res.Error != nil {
				return res.Error
			}
			if res.RowsAffected == 1 {
				row.State = model.NativeDirTaskStateRunning
				row.Attempts++
				claimed = nativeDirTaskToDomain(&row)
				return nil
			}
		}
		return nil
	})
	return claimed, err
}

func (r *nativeDirRepository) HasPendingTask(ctx context.Context, mappingID uint64, kind string) (bool, error) {
	var count int64
	err := r.read(ctx, func(db *gorm.DB) error {
		return db.Model(&model.NativeDirTask{}).
			Where("mapping_id = ? AND kind = ? AND state = ?", mappingID, kind,
				model.NativeDirTaskStatePending).
			Count(&count).Error
	})
	return count > 0, err
}

func (r *nativeDirRepository) ResetRunningTasks(ctx context.Context) error {
	return r.write(ctx, func(db *gorm.DB) error {
		return db.Model(&model.NativeDirTask{}).
			Where("state = ?", model.NativeDirTaskStateRunning).
			Updates(map[string]any{
				"state":      model.NativeDirTaskStatePending,
				"updated_at": time.Now(),
			}).Error
	})
}

func (r *nativeDirRepository) CountPendingTasks(ctx context.Context, mappingID uint64) (int64, error) {
	var count int64
	err := r.read(ctx, func(db *gorm.DB) error {
		return db.Model(&model.NativeDirTask{}).
			Where("mapping_id = ? AND state IN ?", mappingID,
				[]string{model.NativeDirTaskStatePending, model.NativeDirTaskStateRunning}).
			Count(&count).Error
	})
	return count, err
}

func (r *nativeDirRepository) CountFailedTasks(ctx context.Context, mappingID uint64) (int64, error) {
	var count int64
	err := r.read(ctx, func(db *gorm.DB) error {
		return db.Model(&model.NativeDirTask{}).
			Where("mapping_id = ? AND state = ?", mappingID, model.NativeDirTaskStateFailed).
			Count(&count).Error
	})
	return count, err
}

func (r *nativeDirRepository) CancelPendingTasks(ctx context.Context, mappingID uint64) error {
	return r.write(ctx, func(db *gorm.DB) error {
		return db.Where("mapping_id = ? AND state = ?", mappingID, model.NativeDirTaskStatePending).
			Delete(&model.NativeDirTask{}).Error
	})
}

func (r *nativeDirRepository) PurgeFinishedTasks(ctx context.Context, mappingID uint64) error {
	return r.write(ctx, func(db *gorm.DB) error {
		return db.Where("mapping_id = ? AND state IN ?", mappingID,
			[]string{model.NativeDirTaskStateDone, model.NativeDirTaskStateFailed}).
			Delete(&model.NativeDirTask{}).Error
	})
}

// ---------------- conflicts ----------------

func (r *nativeDirRepository) CreateConflict(ctx context.Context, c *domain.NativeDirConflict) error {
	return r.write(ctx, func(db *gorm.DB) error {
		row := nativeDirConflictToModel(c)
		row.ID = 0
		if row.State == "" {
			row.State = model.NativeDirConflictStatePending
		}
		if err := db.Create(row).Error; err != nil {
			return err
		}
		c.ID = row.ID
		c.CreatedAt = row.CreatedAt
		c.UpdatedAt = row.UpdatedAt
		return nil
	})
}

func (r *nativeDirRepository) GetConflict(ctx context.Context, id uint64) (*domain.NativeDirConflict, error) {
	var out *domain.NativeDirConflict
	err := r.read(ctx, func(db *gorm.DB) error {
		var row model.NativeDirConflict
		if err := db.Where("id = ?", id).First(&row).Error; err != nil {
			return err
		}
		out = nativeDirConflictToDomain(&row)
		return nil
	})
	return out, err
}

func (r *nativeDirRepository) ListConflicts(ctx context.Context, mappingID uint64, state string) ([]*domain.NativeDirConflict, error) {
	var out []*domain.NativeDirConflict
	err := r.read(ctx, func(db *gorm.DB) error {
		q := db.Where("mapping_id = ?", mappingID)
		if state != "" {
			q = q.Where("state = ?", state)
		}
		var rows []model.NativeDirConflict
		if err := q.Order("id DESC").Find(&rows).Error; err != nil {
			return err
		}
		for i := range rows {
			out = append(out, nativeDirConflictToDomain(&rows[i]))
		}
		return nil
	})
	return out, err
}

func (r *nativeDirRepository) ListPendingConflictPaths(ctx context.Context, mappingID uint64) (map[string]bool, error) {
	out := make(map[string]bool)
	err := r.read(ctx, func(db *gorm.DB) error {
		var rows []model.NativeDirConflict
		if err := db.Select("path").Where("mapping_id = ? AND state = ?", mappingID, model.NativeDirConflictStatePending).
			Find(&rows).Error; err != nil {
			return err
		}
		for i := range rows {
			out[rows[i].Path] = true
		}
		return nil
	})
	return out, err
}

func (r *nativeDirRepository) CountPendingConflicts(ctx context.Context, mappingID uint64) (int64, error) {
	var count int64
	err := r.read(ctx, func(db *gorm.DB) error {
		return db.Model(&model.NativeDirConflict{}).
			Where("mapping_id = ? AND state = ?", mappingID, model.NativeDirConflictStatePending).
			Count(&count).Error
	})
	return count, err
}

func (r *nativeDirRepository) UpdateConflict(ctx context.Context, c *domain.NativeDirConflict) error {
	return r.write(ctx, func(db *gorm.DB) error {
		return db.Model(&model.NativeDirConflict{}).Where("id = ?", c.ID).Updates(map[string]any{
			"state":           c.State,
			"resolution":      c.Resolution,
			"local_path":      c.LocalPath,
			"local_hash":      c.LocalHash,
			"server_hash":     c.ServerHash,
			"server_revision": c.ServerRevision,
			"base_hash":       c.BaseHash,
			"updated_at":      time.Now(),
		}).Error
	})
}

// Encode/decode helpers for the JSON string list stored in exclude_patterns.
// exclude_patterns 中 JSON 字符串列表的编解码辅助函数。
func encodeStringList(list []string) string {
	if len(list) == 0 {
		return ""
	}
	data, err := json.Marshal(list)
	if err != nil {
		return ""
	}
	return string(data)
}

func decodeStringList(raw string) []string {
	if raw == "" {
		return nil
	}
	var list []string
	if err := json.Unmarshal([]byte(raw), &list); err != nil {
		return nil
	}
	return list
}

func (r *nativeDirRepository) DeleteConflict(ctx context.Context, id uint64) error {
	return r.write(ctx, func(db *gorm.DB) error {
		return db.Where("id = ?", id).Delete(&model.NativeDirConflict{}).Error
	})
}

func (r *nativeDirRepository) DeleteConflicts(ctx context.Context, mappingID uint64) error {
	return r.write(ctx, func(db *gorm.DB) error {
		return db.Where("mapping_id = ?", mappingID).Delete(&model.NativeDirConflict{}).Error
	})
}
