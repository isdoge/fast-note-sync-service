// Package service implements the business logic layer
// Package service 实现业务逻辑层
package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/haierkeys/fast-note-sync-service/internal/domain"
	"github.com/haierkeys/fast-note-sync-service/internal/dto"
	"github.com/haierkeys/fast-note-sync-service/pkg/app"
	"github.com/haierkeys/fast-note-sync-service/pkg/code"
	pkgdiff "github.com/haierkeys/fast-note-sync-service/pkg/diff"
	"github.com/haierkeys/fast-note-sync-service/pkg/keyedmutex"
	"github.com/haierkeys/fast-note-sync-service/pkg/timex"
	"github.com/haierkeys/fast-note-sync-service/pkg/util"
	"github.com/sergi/go-diff/diffmatchpatch"
	"go.uber.org/zap"
	"golang.org/x/sync/singleflight"
	"gorm.io/gorm"
)

// NoteHistoryService defines the note history business service interface
// NoteHistoryService 定义笔记历史业务服务接口
type NoteHistoryService interface {
	// Get retrieves note history details for a specified ID
	// Get 获取指定 ID 的笔记历史详情
	Get(ctx context.Context, uid int64, id int64) (*dto.NoteHistoryDTO, error)

	// GetByNoteIDAndHash retrieves history record by note ID and content hash
	// GetByNoteIDAndHash 根据笔记 ID 和内容哈希获取历史记录
	GetByNoteIDAndHash(ctx context.Context, uid int64, noteID int64, contentHash string) (*dto.NoteHistoryDTO, error)

	// List retrieves history version list for a specified note
	// List 获取指定笔记的历史版本列表
	List(ctx context.Context, uid int64, params *dto.NoteHistoryListRequest, pager *app.Pager) ([]*dto.NoteHistoryNoContentDTO, int64, error)

	// RestoreFromHistory restores note content from a history version in the requested vault.
	// vaultName is required; the history and the target note must both belong to that vault.
	// RestoreFromHistory 从历史版本恢复笔记内容。vaultName 必填，历史与目标笔记都必须属于该库。
	RestoreFromHistory(ctx context.Context, uid int64, historyID int64, vaultName string) (*dto.NoteDTO, error)

	// ProcessDelay processes note history with delay (calculates diff and saves patch version)
	// ProcessDelay 延时处理笔记历史（计算 diff 并保存补丁版本）
	ProcessDelay(ctx context.Context, noteID int64, uid int64) error

	// Migrate handles note history migration
	// Migrate 处理笔记历史迁移
	Migrate(ctx context.Context, oldNoteID, newNoteID int64, uid int64) error

	// CleanupByTime cleans up history records by cutoff time, keeping recent N versions per note
	// CleanupByTime 按截止时间清理历史记录，保留每个笔记最近 N 个版本
	CleanupByTime(ctx context.Context, cutoffTime int64, keepVersions int) error
}

// noteHistoryService implementation of NoteHistoryService interface
// noteHistoryService 实现 NoteHistoryService 接口
type noteHistoryService struct {
	historyRepo    domain.NoteHistoryRepository // History repository // 历史记录仓库
	noteRepo       domain.NoteRepository        // Note repository // 笔记仓库
	userRepo       domain.UserRepository        // User repository // 用户仓库
	vaultService   VaultService                 // Vault service // 仓库服务
	folderService  FolderService                // Folder service // 文件夹服务
	noteService    NoteService                  // Note service // 笔记服务
	backupService  BackupService                // Backup service // 备份服务
	gitSyncService GitSyncService               // Git sync service // Git 同步服务
	sf             *singleflight.Group          // Singleflight group // 并发请求合并组
	kmu            *keyedmutex.KeyedMutex       // Per-note mutex to serialize delayed history processing // 按用户和笔记串行化延时历史处理
	logger         *zap.Logger                  // Logger // 日志对象
	config         *AppServiceConfig            // Service configuration // 服务配置
}

// NewNoteHistoryService creates NoteHistoryService instance
// NewNoteHistoryService 创建 NoteHistoryService 实例
func NewNoteHistoryService(historyRepo domain.NoteHistoryRepository, noteRepo domain.NoteRepository, userRepo domain.UserRepository, vaultSvc VaultService, folderSvc FolderService, noteSvc NoteService, backupSvc BackupService, gitSyncSvc GitSyncService, logger *zap.Logger, config *AppServiceConfig) NoteHistoryService {
	if config == nil {
		defaultHistoryKeepVersions := 100
		config = &AppServiceConfig{HistoryKeepVersions: &defaultHistoryKeepVersions}
	}
	return &noteHistoryService{
		historyRepo:    historyRepo,
		noteRepo:       noteRepo,
		userRepo:       userRepo,
		vaultService:   vaultSvc,
		folderService:  folderSvc,
		noteService:    noteSvc,
		backupService:  backupSvc,
		gitSyncService: gitSyncSvc,
		sf:             &singleflight.Group{},
		kmu:            keyedmutex.New(),
		logger:         logger,
		config:         config,
	}
}

// domainToDTO converts domain model to DTO (includes diff calculation)
// domainToDTO 将领域模型转换为 DTO（包含 diff 计算）
func (s *noteHistoryService) domainToDTO(history *domain.NoteHistory) *dto.NoteHistoryDTO {
	if history == nil {
		return nil
	}

	dmp := diffmatchpatch.New()

	// Add recover protection as a second line of defense
	defer func() {
		if r := recover(); r != nil {
			s.logger.Error("Panic recovered in domainToDTO",
				zap.Any("panic", r),
				zap.Int64("historyID", history.ID))
		}
	}()

	content := history.Content
	restoredNewVersion, ok := restoreHistoryContent(content, history.DiffPatch)
	if !ok {
		return nil
	}
	detail := historySnapshotDTO(history)
	detail.Diffs = dmp.DiffMain(content, restoredNewVersion, false)
	return detail
}

// 同步合并按变更前的哈希取原始快照，不依赖生成下一版本的补丁。
func historySnapshotDTO(history *domain.NoteHistory) *dto.NoteHistoryDTO {
	return &dto.NoteHistoryDTO{
		ID:            history.ID,
		NoteID:        history.NoteID,
		VaultID:       history.VaultID,
		Path:          history.Path,
		Content:       history.Content,
		ContentHash:   history.ContentHash,
		ClientName:    history.ClientName,
		ClientType:    history.ClientType,
		ClientVersion: history.ClientVersion,
		Version:       history.Version,
		CreatedAt:     timex.Time(history.CreatedAt),
	}
}

// domainToNoContentDTO converts domain model to DTO without content
// domainToNoContentDTO 将领域模型转换为不含内容的 DTO
func (s *noteHistoryService) domainToNoContentDTO(history *domain.NoteHistory) *dto.NoteHistoryNoContentDTO {
	if history == nil {
		return nil
	}
	return &dto.NoteHistoryNoContentDTO{
		ID:            history.ID,
		NoteID:        history.NoteID,
		VaultID:       history.VaultID,
		Path:          history.Path,
		ClientName:    history.ClientName,
		ClientType:    history.ClientType,
		ClientVersion: history.ClientVersion,
		Version:       history.Version,
		CreatedAt:     timex.Time(history.CreatedAt),
	}
}

// Get retrieves note history details for a specified ID
// Get 获取指定 ID 的笔记历史详情
func (s *noteHistoryService) Get(ctx context.Context, uid int64, id int64) (*dto.NoteHistoryDTO, error) {
	history, err := s.historyRepo.GetByID(ctx, id, uid)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, code.ErrorHistoryNotFound
		}
		return nil, code.ErrorDBQuery.WithDetails(err.Error())
	}
	detail := s.domainToDTO(history)
	if detail == nil {
		return nil, code.ErrorHistoryNotFound.WithDetails("failed to apply note history patch")
	}
	return detail, nil
}

// GetByNoteIDAndHash retrieves history record by note ID and content hash
// GetByNoteIDAndHash 根据笔记 ID 和内容哈希获取历史记录
func (s *noteHistoryService) GetByNoteIDAndHash(ctx context.Context, uid int64, noteID int64, contentHash string) (*dto.NoteHistoryDTO, error) {
	history, err := s.historyRepo.GetByNoteIDAndHash(ctx, noteID, contentHash, uid)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil // Return nil when record not found, caller will handle // 记录不存在时返回 nil，调用方会处理
		}
		return nil, code.ErrorDBQuery.WithDetails(err.Error())
	}
	if history == nil {
		return nil, nil
	}
	if !utf8.ValidString(history.Content) {
		return nil, code.ErrorHistoryNotFound.WithDetails("invalid note history snapshot")
	}
	return historySnapshotDTO(history), nil
}

// List retrieves history version list for a specified note
// List 获取指定笔记的历史版本列表
func (s *noteHistoryService) List(ctx context.Context, uid int64, params *dto.NoteHistoryListRequest, pager *app.Pager) ([]*dto.NoteHistoryNoContentDTO, int64, error) {
	// Use VaultService.MustGetID to retrieve VaultID
	// 使用 VaultService.MustGetID 获取 VaultID
	vaultID, err := s.vaultService.MustGetID(ctx, uid, params.Vault)
	if err != nil {
		return nil, 0, err
	}

	pathHash := params.PathHash
	if pathHash == "" {
		pathHash = util.EncodeHash32(params.Path)
	}

	// Get note ID. The request already carries the path, so use it to isolate
	// hash collisions; the repository falls back to the hash-only lookup when
	// the path is empty (legacy clients).
	// 获取笔记 ID。入参已带路径时按路径隔离哈希碰撞；路径为空（旧客户端）时
	// 仓储内部退回纯哈希查询。
	note, err := s.noteRepo.GetByPathHashAndPathIncludeRecycle(ctx, pathHash, params.Path, vaultID, uid, params.IsRecycle)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, 0, code.ErrorNoteNotFound
		}
		return nil, 0, code.ErrorDBQuery.WithDetails(err.Error())
	}
	if note == nil {
		return nil, 0, code.ErrorNoteNotFound
	}

	// Get history record list
	// 获取历史记录列表
	histories, count, err := s.historyRepo.ListByNoteID(ctx, note.ID, pager.Page, pager.PageSize, uid)
	if err != nil {
		return nil, 0, code.ErrorDBQuery.WithDetails(err.Error())
	}

	var results []*dto.NoteHistoryNoContentDTO
	for _, h := range histories {
		results = append(results, s.domainToNoContentDTO(h))
	}
	return results, count, nil
}

// ProcessDelay processes note history with delay (calculates diff and saves patch version)
// ProcessDelay 延时处理笔记历史（计算 diff 并保存补丁版本）
func (s *noteHistoryService) ProcessDelay(ctx context.Context, noteID int64, uid int64) error {
	// 同一用户的同一笔记串行处理，避免并发回调读到同一快照后生成重复版本号。
	// 注意 RestoreFromHistory 会调用这里，外层不要持同一把锁，避免自锁死锁。
	if s.kmu != nil {
		unlock := s.kmu.Lock(fmt.Sprintf("history_delay_%d_%d", uid, noteID))
		defer unlock()
	}

	note, err := s.noteRepo.GetByID(ctx, noteID, uid)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return code.ErrorNoteNotFound
		}
		return code.ErrorDBQuery.WithDetails(err.Error())
	}

	// 正文已超过保留期清理的墓碑没有内容可比较；直接返回，避免为已删除资源生成空历史。
	// A tombstone whose body was purged has nothing to diff; return early instead of
	// creating empty history for a deleted resource.
	if note.ContentPurged != 0 {
		return nil
	}

	if note.Content == note.ContentLastSnapshot {
		// 内容未变但哈希不一致（如空笔记：EncodeHash32("") 为 "0"，快照哈希默认为 ""）时同步快照哈希，
		// 否则该笔记每次启动都会被 ListContentUnchanged 重新调度（#499）
		if note.ContentHash != note.ContentLastSnapshotHash {
			return s.noteRepo.UpdateSnapshot(ctx, note.Content, note.ContentHash, note.Version, note.ID, uid)
		}
		return nil
	}

	// Calculate diff
	// 计算 diff
	dmp := diffmatchpatch.New()

	// Add recover protection
	var patchText string
	content1 := s.ensureValidUTF8(note.ContentLastSnapshot)
	snapshotHash := note.ContentLastSnapshotHash
	if content1 != note.ContentLastSnapshot {
		snapshotHash = util.EncodeHash32(content1)
	}
	func() {
		defer func() {
			if r := recover(); r != nil {
				s.logger.Error("Panic recovered in ProcessDelay during diff calculation",
					zap.Any("panic", r),
					zap.Int64("noteID", noteID))
			}
		}()

		content2 := s.ensureValidUTF8(note.Content)

		diffs := dmp.DiffMain(content1, content2, false)
		// 等价于 dmp.PatchToText(dmp.PatchMake(content1, diffs))，避免大笔记峰值内存随补丁数 × 笔记大小增长（#499）
		patchText = pkgdiff.PatchText(dmp, content1, diffs)
	}()

	if patchText == "" && note.Content != note.ContentLastSnapshot {
		// If patch calculation failed (due to panic and recover), we don't proceed with history creation
		// to avoid saving corrupted data.
		return nil
	}

	latestVersion, err := s.historyRepo.GetLatestVersion(ctx, note.ID, uid)
	if err != nil {
		return code.ErrorDBQuery.WithDetails(err.Error())
	}

	history := &domain.NoteHistory{
		NoteID:        note.ID,
		VaultID:       note.VaultID,
		Path:          note.Path,
		DiffPatch:     patchText,
		Content:       content1,
		ContentHash:   snapshotHash,
		ClientName:    note.ClientName,
		ClientType:    note.ClientType,
		ClientVersion: note.ClientVersion,
		Version:       latestVersion + 1,
		CreatedAt:     note.UpdatedAt,
	}

	_, err = s.historyRepo.Create(ctx, history, uid)
	if err != nil {
		return code.ErrorDBQuery.WithDetails(err.Error())
	}

	// Update ContentLastSnapshot
	// 更新 ContentLastSnapshot
	if err := s.noteRepo.UpdateSnapshot(ctx, note.Content, note.ContentHash, latestVersion+1, note.ID, uid); err != nil {
		return err
	}

	// Check version count limit, delete oldest version when exceeding limit
	// 检查版本数量限制，超过限制时删除最旧的版本
	return s.cleanupExcessVersions(ctx, noteID, uid)
}

// Migrate handles note history migration
// Migrate 处理笔记历史迁移
func (s *noteHistoryService) Migrate(ctx context.Context, oldNoteID, newNoteID int64, uid int64) error {
	return s.historyRepo.Migrate(ctx, oldNoteID, newNoteID, uid)
}

// 历史保存变更前的正文。只有解析和所有分块都成功时，结果才可以写回，包括空正文。
func restoreHistoryContent(content, patch string) (string, bool) {
	if !utf8.ValidString(content) || !utf8.ValidString(patch) {
		return "", false
	}
	if patch == "" {
		return content, true
	}
	// 损坏的历史可能触发补丁库异常。恢复后返回零值，拒绝写回。
	defer func() { _ = recover() }()
	dmp := diffmatchpatch.New()
	patches, err := dmp.PatchFromText(patch)
	if err != nil || len(patches) == 0 {
		return "", false
	}
	restored, applied := dmp.PatchApply(patches, content)
	for _, ok := range applied {
		if !ok {
			return "", false
		}
	}
	return restored, len(applied) > 0 && utf8.ValidString(restored)
}

// RestoreFromHistory restores note content from a history version
// Restores to the content after the modification of this history version
// RestoreFromHistory 从历史版本恢复笔记内容
// 恢复到该历史版本修改后的内容
func (s *noteHistoryService) RestoreFromHistory(ctx context.Context, uid int64, historyID int64, vaultName string) (*dto.NoteDTO, error) {
	// 0. Resolve the requested vault before any writes or history scheduling.
	// vaultName is mandatory so callers cannot bypass vault isolation by omitting it.
	// MustGetID only looks up an existing vault and never auto-creates one.
	// 0. 在任何写入或历史调度之前先解析请求指定的笔记库。
	// vaultName 必填，避免调用方省略库名绕过隔离；MustGetID 只查询已有库，不会自动创建。
	if vaultName == "" {
		return nil, code.ErrorInvalidParams.WithDetails("vault is required")
	}
	if s.vaultService == nil {
		return nil, code.ErrorVaultNotFound
	}
	expectedVaultID, err := s.vaultService.MustGetID(ctx, uid, vaultName)
	if err != nil {
		return nil, err
	}

	// 1. Get history record
	// 1. 获取历史记录
	history, err := s.historyRepo.GetByID(ctx, historyID, uid)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, code.ErrorHistoryNotFound
		}
		return nil, code.ErrorDBQuery.WithDetails(err.Error())
	}
	// 请求库与历史所属库必须一致（不再是“成功但广播/写入错库”）。
	// The requested vault must match the history's vault (never restore/broadcast into another vault).
	if history.VaultID != expectedVaultID {
		return nil, code.ErrorHistoryNotFound
	}

	// 2. Get current note
	// 2. 获取当前笔记
	note, err := s.noteRepo.GetByID(ctx, history.NoteID, uid)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, code.ErrorNoteNotFound
		}
		return nil, code.ErrorDBQuery.WithDetails(err.Error())
	}
	// 目标笔记必须与历史、请求库同库。
	// The target note must live in both the history vault and the requested vault.
	if note.VaultID != expectedVaultID {
		return nil, code.ErrorNoteNotFound
	}

	// 3. 恢复失败时不修改笔记，也不触发后续快照或广播。
	restoredContent, ok := restoreHistoryContent(history.Content, history.DiffPatch)
	if !ok {
		s.logger.Warn("Failed to apply note history patch", zap.Int64("historyID", historyID))
		return nil, code.ErrorHistoryNotFound.WithDetails("failed to apply note history patch")
	}

	// 4. Calculate hash of restored content
	// 4. 计算恢复内容的哈希
	restoredContentHash := util.EncodeHash32(restoredContent)

	// Debug log
	// 调试日志
	s.logger.Info("RestoreFromHistory",
		zap.Int64("historyID", historyID),
		zap.Int64("version", history.Version),
		zap.Int("beforeContentLen", len(history.Content)),
		zap.Int("afterContentLen", len(restoredContent)),
	)

	// 5. Update note with restored content and set modification time
	// 5. 使用恢复的内容更新笔记, 并设置修改时间
	note.Content = restoredContent
	note.ContentHash = restoredContentHash
	note.Mtime = timex.Now().UnixMilli()
	note.Action = domain.NoteActionModify
	note.Rename = 0
	// 从历史版本恢复会写回真实正文，因此同时清除“正文已清理”标记。
	// Restoring from history writes real content back, so clear the purged marker.
	note.ContentPurged = 0
	// 恢复后正文长度已变，Size 必须随内容重算，否则列表/MCP note_list 报告旧值（#360）
	// The restored body length differs; Size must follow the content or list/MCP note_list
	// keeps reporting the stale value (#360)
	note.Size = int64(len(restoredContent))

	// 6. Update note
	// 6. 更新笔记
	updated, err := s.noteRepo.Update(ctx, note, uid)
	if err != nil {
		return nil, code.ErrorDBQuery.WithDetails(err.Error())
	}

	vaultID := history.VaultID
	go s.folderService.SyncResourceFID(context.Background(), uid, vaultID, []int64{updated.ID}, nil)
	go s.noteService.CountSizeSum(context.Background(), vaultID, uid)
	go s.noteService.UpdateNoteLinks(context.Background(), updated.ID, updated.Content, vaultID, uid)
	go s.noteService.UpdateNoteTags(context.Background(), updated.ID, updated.Content, vaultID, uid)

	NoteHistoryDelayPush(updated.ID, uid)

	// Notify backup and git sync services
	// 通知备份和 Git 同步服务
	if s.backupService != nil {
		go s.backupService.NotifyUpdated(uid)
	}
	if s.gitSyncService != nil {
		go s.gitSyncService.NotifyUpdated(uid, vaultID)
	}
	if err := s.ProcessDelay(ctx, updated.ID, uid); err != nil {
		s.logger.Warn("RestoreFromHistory: failed to create history",
			zap.Int64("noteID", updated.ID),
			zap.Error(err))
	}

	// 8. Return updated note DTO
	// 8. 返回更新后的笔记 DTO
	return &dto.NoteDTO{
		ID:               updated.ID,
		Action:           string(updated.Action),
		Path:             updated.Path,
		PathHash:         updated.PathHash,
		Content:          updated.Content,
		ContentHash:      updated.ContentHash,
		Version:          updated.Version,
		Ctime:            updated.Ctime,
		Mtime:            updated.Mtime,
		UpdatedTimestamp: updated.UpdatedTimestamp,
		UpdatedAt:        timex.Time(updated.UpdatedAt),
		CreatedAt:        timex.Time(updated.CreatedAt),
	}, nil
}

// CleanupByTime cleans up history records by cutoff time, keeping recent N versions per note
// CleanupByTime 按截止时间清理历史记录，保留每个笔记最近 N 个版本
func (s *noteHistoryService) CleanupByTime(ctx context.Context, cutoffTime int64, keepVersions int) error {
	// Get all user UIDs
	// 获取所有用户 UID
	uids, err := s.userRepo.GetAllUIDs(ctx)
	if err != nil {
		return code.ErrorDBQuery.WithDetails(err.Error())
	}

	var totalCleaned int64
	for i, uid := range uids {
		// Add staggered delay to avoid triggering a large number of write transactions at once
		// 增加错峰延迟，避免瞬间触发大量写事务
		if i > 0 {
			time.Sleep(500 * time.Millisecond)
		}
		// Get note IDs with old history records for this user
		// 获取该用户有旧历史记录的笔记 ID
		noteIDs, err := s.historyRepo.GetNoteIDsWithOldHistory(ctx, cutoffTime, uid)
		if err != nil {
			s.logger.Error("failed to get note IDs with old history",
				zap.Int64("uid", uid),
				zap.Error(err))
			continue
		}

		for _, noteID := range noteIDs {
			// Delete old versions, keep recent N versions
			// 删除旧版本，保留最近 N 个版本
			if err := s.historyRepo.DeleteOldVersions(ctx, noteID, cutoffTime, keepVersions, uid); err != nil {
				s.logger.Error("failed to cleanup history",
					zap.Int64("uid", uid),
					zap.Int64("noteID", noteID),
					zap.Error(err))
				continue
			}
			totalCleaned++
		}
	}

	s.logger.Info("note history cleanup completed",
		zap.Int64("cutoffTime", cutoffTime),
		zap.Int("keepVersions", keepVersions),
		zap.Int64("notesProcessed", totalCleaned))

	return nil
}

// cleanupExcessVersions cleans up history records exceeding version count limit
// Batch-deletes versions beyond HistoryKeepVersions without loading history content
// cleanupExcessVersions 清理超过版本数量限制的历史记录
// 超过 HistoryKeepVersions 的版本直接批量删除，不加载历史正文
func (s *noteHistoryService) cleanupExcessVersions(ctx context.Context, noteID int64, uid int64) error {
	// Get version retention count from configuration
	// 获取配置中的版本保留数
	keepVersions := 100 // Default value // 默认值
	if s.config != nil && s.config.HistoryKeepVersions != nil {
		if *s.config.HistoryKeepVersions == 0 {
			// Explicit 0 means keep unlimited versions, skip cleanup entirely
			// 显式 0 表示无限保留版本，不做清理
			return nil
		}
		if *s.config.HistoryKeepVersions > 0 {
			keepVersions = *s.config.HistoryKeepVersions
		}
	}

	// Batch-delete excess versions without loading historical note contents into memory.
	// 批量清理超量历史记录与磁盘目录，不再全量加载历史正文进内存。
	if err := s.historyRepo.DeleteExcessByNoteID(ctx, noteID, keepVersions, uid); err != nil {
		s.logger.Warn("failed to delete excess history versions",
			zap.Int64("noteID", noteID),
			zap.Int("keepVersions", keepVersions),
			zap.Int64("uid", uid),
			zap.Error(err))
		return nil // Does not affect main flow // 不影响主流程
	}

	return nil
}

// ensureValidUTF8 ensures the string is valid UTF-8
// ensureValidUTF8 确保字符串是有效的 UTF-8 编码
func (s *noteHistoryService) ensureValidUTF8(str string) string {
	if utf8.ValidString(str) {
		return str
	}
	return strings.ToValidUTF8(str, "")
}

// Verify noteHistoryService implements NoteHistoryService interface
// 确保 noteHistoryService 实现了 NoteHistoryService 接口
var _ NoteHistoryService = (*noteHistoryService)(nil)
