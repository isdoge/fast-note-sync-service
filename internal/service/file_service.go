// Package service implements the business logic layer
// Package service 实现业务逻辑层
package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/haierkeys/fast-note-sync-service/internal/domain"
	"github.com/haierkeys/fast-note-sync-service/internal/dto"
	"github.com/haierkeys/fast-note-sync-service/pkg/app"
	"github.com/haierkeys/fast-note-sync-service/pkg/code"
	"github.com/haierkeys/fast-note-sync-service/pkg/keyedmutex"
	"github.com/haierkeys/fast-note-sync-service/pkg/logger"
	"github.com/haierkeys/fast-note-sync-service/pkg/safego"
	"github.com/haierkeys/fast-note-sync-service/pkg/timex"
	"github.com/haierkeys/fast-note-sync-service/pkg/util"
	"go.uber.org/zap"
	"golang.org/x/sync/singleflight"
	"gorm.io/gorm"
)

// FileService defines the file business service interface
// FileService 定义文件业务服务接口
// fileWriteLockKey 是附件同路径写入互斥锁的 key。读侧（带 rangeRevision 的 GetContentInfo）必须
// 用同一个 key，才能与 UpdateOrCreate 内的 rename 顶替互斥，保证“查到的版本”与“打开的句柄”一致。
// fileWriteLockKey is the per-path write-lock key for attachments. The revision-pinned read
// path (GetContentInfo with rangeRevision) must use the very same key so it excludes the
// rename UpdateOrCreate performs, keeping "the revision seen" and "the handle opened" consistent.
func fileWriteLockKey(uid, vaultID int64, path string) string {
	return fmt.Sprintf("update_or_create_%d_%d_%s", uid, vaultID, path)
}

// ErrRangeRevisionMismatch 表示 GET /api/file 携带的 rangeRevision 与附件当前 revision 不等。
// 分片下载靠它发现文件在两次 Range 请求之间被改动；接口层应回 HTTP 412，让客户端整体重取。
// ErrRangeRevisionMismatch reports that the rangeRevision carried by GET /api/file does not
// match the attachment's current revision. A chunked download uses it to detect that the file
// changed between two Range requests; the handler maps it to HTTP 412 so the client refetches.
var ErrRangeRevisionMismatch = errors.New("file revision does not match rangeRevision")

type FileService interface {
	// Get retrieves a single file
	// Get 获取单条文件
	Get(ctx context.Context, uid int64, params *dto.FileGetRequest) (*dto.FileDTO, error)

	// UpdateCheck checks if file needs updating
	// UpdateCheck 检查文件是否需要更新
	UpdateCheck(ctx context.Context, uid int64, params *dto.FileUpdateCheckRequest) (string, *dto.FileDTO, error)

	// UploadCheck checks file upload (alias for UpdateCheck, used for WebSocket upload check)
	// UploadCheck 检查文件上传（UpdateCheck 的别名，用于 WebSocket 上传检查）
	UploadCheck(ctx context.Context, uid int64, params *dto.FileUpdateCheckRequest) (string, *dto.FileDTO, error)

	// UpdateOrCreate creates or modifies a file
	// UpdateOrCreate 创建或修改文件
	UpdateOrCreate(ctx context.Context, uid int64, params *dto.FileUpdateRequest, mtimeCheck bool) (bool, *dto.FileDTO, error)

	// UploadComplete completes file upload (alias for UpdateOrCreate, used for WebSocket upload completion)
	// UploadComplete 完成文件上传（UpdateOrCreate 的别名，用于 WebSocket 上传完成）
	UploadComplete(ctx context.Context, uid int64, params *dto.FileUpdateRequest) (bool, *dto.FileDTO, error)

	// Delete deletes a file
	// Delete 删除文件
	Delete(ctx context.Context, uid int64, params *dto.FileDeleteRequest) (*dto.FileDTO, error)

	// List retrieves file list
	// List 获取文件列表
	List(ctx context.Context, uid int64, params *dto.FileListRequest, pager *app.Pager) ([]*dto.FileDTO, int, error)

	// ListByLastTime retrieves files updated after lastTime
	// ListByLastTime 获取在 lastTime 之后更新的文件
	ListByLastTime(ctx context.Context, uid int64, params *dto.FileSyncRequest) ([]*dto.FileDTO, error)

	// GetPathsMetaBatch 按完整路径批量获取附件元数据（含所有状态），
	// 供增量同步窗口外条目比对使用。
	// GetPathsMetaBatch batch-fetches file metadata by full path (all statuses)
	// for diffing out-of-window entries in incremental sync.
	GetPathsMetaBatch(ctx context.Context, uid int64, vault string, paths []string) (map[string]*dto.FileDTO, error)

	// CountSizeSum counts total number and total size of files in a vault
	// CountSizeSum 统计 vault 中文件总数与总大小
	CountSizeSum(ctx context.Context, vaultID int64, uid int64) error

	// Cleanup cleans up expired soft-deleted files
	// Cleanup 清理过期的软删除文件
	Cleanup(ctx context.Context, uid int64) error

	// CleanupByTime cleans up expired soft-deleted files for all users by cutoff time
	// CleanupByTime 按截止时间清理所有用户的过期软删除文件
	CleanupByTime(ctx context.Context, cutoffTime int64) error

	// ResolveEmbedLinks resolves local file links in note content
	// ResolveEmbedLinks 解析笔记内容中的本地文件链接
	ResolveEmbedLinks(ctx context.Context, uid int64, vaultName string, notePath string, content string) (map[string]string, error)

	// GetContent retrieves raw content of note or attachment file
	// GetContent 获取笔记或附件文件的原始内容
	GetContent(ctx context.Context, uid int64, params *dto.FileGetRequest) (io.ReadCloser, string, int64, string, error)

	// GetContentInfo retrieves file metadata and path for zero-copy download
	// GetContentInfo 获取文件的元数据和路径，用于零拷贝下载
	// 返回的 revision 是附件当前的服务端版本令牌；params.RangeRevision 非空且与之不等时返回 ErrRangeRevisionMismatch。
	// 带 RangeRevision 时会在与写入路径同一把按路径互斥锁内完成查库、版本核对和 os.Open，并把已打开的
	// 句柄通过 file 返回（调用方负责 Close）；这样 rename 替换不可能插在“查到版本”与“打开文件”之间。
	// 不带 RangeRevision 时不持锁也不打开文件，file 为 nil，沿用旧行为。
	GetContentInfo(ctx context.Context, uid int64, params *dto.FileGetRequest) (savePath string, contentType string, mtime int64, etag string, fileName string, revision string, file *os.File, err error)

	// Restore restores a file (from recycle bin)
	// Restore 恢复文件（从回收站恢复）
	Restore(ctx context.Context, uid int64, params *dto.FileRestoreRequest) (*dto.FileDTO, error)
	// Rename renames a file
	// Rename 重命名文件
	Rename(ctx context.Context, uid int64, params *dto.FileRenameRequest) (*dto.FileDTO, *dto.FileDTO, error)
	// WithClient sets client info
	// WithClient 设置客户端信息
	WithClient(clientType, name, version string) FileService

	// RecycleClear cleans up the recycle bin
	// RecycleClear 清理回收站
	RecycleClear(ctx context.Context, uid int64, params *dto.FileRecycleClearRequest) error

	// CleanDuplicateFiles cleans up duplicate file records
	// CleanDuplicateFiles 清理重复的文件记录
	CleanDuplicateFiles(ctx context.Context, uid int64, vaultID int64) error

	// CleanDuplicateFilesAll cleans up duplicate file records for all users
	// CleanDuplicateFilesAll 清理所有用户的重复文件记录
	CleanDuplicateFilesAll(ctx context.Context) error
}

// fileService implementation of FileService interface
// fileService 实现 FileService 接口
type fileService struct {
	userRepo       domain.UserRepository  // User repository // 用户仓库
	fileRepo       domain.FileRepository  // File repository // 文件仓库
	noteRepo       domain.NoteRepository  // Note repository // 笔记仓库
	vaultService   VaultService           // Vault service // 仓库服务
	folderService  FolderService          // Folder service // 文件夹服务
	syncLogService SyncLogService         // Sync log service // 同步日志服务
	sf             *singleflight.Group    // Singleflight group // 并发请求合并组
	kmu            *keyedmutex.KeyedMutex // Per-key mutex for write paths that must not share results across callers // 用于写路径的按 key 互斥锁，避免调用方之间共享结果
	clientType     string                 // Client type // 客户端类型
	clientName     string                 // Client name // 客户端名称
	clientVer      string                 // Client version // 客户端版本
	config         *ServiceConfig         // Service configuration // 服务配置
	backupService  BackupService          // Backup service // 备份服务
	gitSyncService GitSyncService         // Git sync service // Git 同步服务
	onVaultUpdated func(uid, vaultID int64) // Native-directory hook // 本地目录变更通知钩子
	countTimers    *sync.Map              // Timers for CountSizeSum debounce // CountSizeSum 防抖计时器
}

func (s *fileService) setVaultMutationHook(fn func(uid, vaultID int64)) {
	s.onVaultUpdated = fn
}

// NewFileService creates FileService instance
// NewFileService 创建 FileService 实例
func NewFileService(userRepo domain.UserRepository, fileRepo domain.FileRepository, noteRepo domain.NoteRepository, vaultSvc VaultService, folderSvc FolderService, backupSvc BackupService, gitSyncSvc GitSyncService, syncLogSvc SyncLogService, config *ServiceConfig) FileService {
	return &fileService{
		userRepo:       userRepo,
		fileRepo:       fileRepo,
		noteRepo:       noteRepo,
		vaultService:   vaultSvc,
		folderService:  folderSvc,
		backupService:  backupSvc,
		gitSyncService: gitSyncSvc,
		syncLogService: syncLogSvc,
		sf:             &singleflight.Group{},
		kmu:            keyedmutex.New(),
		config:         config,
		countTimers:    &sync.Map{},
	}
}

// domainToDTO converts domain model to DTO
// domainToDTO 将领域模型转换为 DTO
func (s *fileService) domainToDTO(file *domain.File) *dto.FileDTO {
	if file == nil {
		return nil
	}
	return &dto.FileDTO{
		ID:               file.ID,
		Action:           string(file.Action),
		Path:             file.Path,
		PathHash:         file.PathHash,
		ContentHash:      file.ContentHash,
		SavePath:         file.SavePath,
		Rename:           file.Rename,
		Size:             file.Size,
		Ctime:            file.Ctime,
		Mtime:            file.Mtime,
		Revision:         file.Revision,
		UpdatedTimestamp: file.UpdatedTimestamp,
	}
}

// Get retrieves a single file
// Get 获取单条文件
func (s *fileService) Get(ctx context.Context, uid int64, params *dto.FileGetRequest) (*dto.FileDTO, error) {
	// Use VaultService.MustGetID to retrieve VaultID
	// 使用 VaultService.MustGetID 获取 VaultID
	vaultID, err := s.vaultService.MustGetID(ctx, uid, params.Vault)
	if err != nil {
		return nil, err
	}

	file, err := s.fileRepo.GetByPathHashAndPath(ctx, params.PathHash, params.Path, vaultID, uid)
	if err != nil {
		return nil, err
	}

	return s.domainToDTO(file), nil
}

// UpdateCheck checks if file needs updating
// UpdateCheck 检查文件是否需要更新
func (s *fileService) UpdateCheck(ctx context.Context, uid int64, params *dto.FileUpdateCheckRequest) (string, *dto.FileDTO, error) {
	// Use VaultService.MustGetID to retrieve VaultID
	// 使用 VaultService.MustGetID 获取 VaultID
	vaultID, err := s.vaultService.MustGetID(ctx, uid, params.Vault)
	if err != nil {
		return "", nil, err
	}

	file, _ := s.fileRepo.GetByPathHashAndPath(ctx, params.PathHash, params.Path, vaultID, uid)
	if file != nil {
		// Check if file is deleted
		// 检查文件是否已删除
		if file.Action == domain.FileActionDelete {
			return "Create", nil, nil
		}

		// Check if content is consistent
		// 检查内容是否一致
		if file.ContentHash == params.ContentHash && !sameSampleForcedWrite(params.Baseline, file.Size) {
			mode, fileDTO := s.reconcileContentEqual(ctx, uid, file, params)
			return mode, fileDTO, nil
		}

		// 存量大文件哈希口径桥接：旧版服务端把 >10MB 附件存成「前 5MB + 后 5MB」，
		// 新版插件按「前 5MB + 中 5MB + 后 5MB」上报。若磁盘上的实体文件确实与客户端
		// 哈希一致，就把库内该行的 content_hash 就地升级为三分段哈希，避免用户升级后
		// 把几百 MB 大附件全部重传一遍。
		// Legacy large-file hash bridge: the old server stored >10MB attachments with a
		// head+tail sample, while the new plugin reports head+middle+tail. If the payload
		// on disk genuinely matches the client's hash, upgrade the stored content_hash in
		// place instead of forcing every user to re-upload their large attachments.
		if aligned, aerr := s.realignLegacyLargeFileHash(ctx, uid, file, params); aerr != nil {
			// 兼容分支失败必须放行正常上传，不能让通知路径阻断同步。
			// A failing bridge must fall through to the normal upload path.
			zap.L().Warn("legacy large-file hash realign failed",
				zap.Int64(logger.FieldUID, uid),
				zap.Int64("fileId", file.ID),
				zap.String(logger.FieldPath, file.Path),
				zap.String(logger.FieldMethod, "FileService.UpdateCheck"),
				zap.Error(aerr),
			)
		} else if aligned && !sameSampleForcedWrite(params.Baseline, file.Size) {
			mode, fileDTO := s.reconcileContentEqual(ctx, uid, file, params)
			return mode, fileDTO, nil
		}

		return "UpdateContent", s.domainToDTO(file), nil
	}
	return "Create", nil, nil
}

// sameSampleForcedWrite reports whether a content-equal check must still be treated as
// a real upload. Files above util.FileHashSampleCoverage are identified by a hash that
// samples only part of their bytes, so two different payloads can share one hash. When
// the user explicitly resolved a conflict (keep local / keep both) the client needs
// those new bytes stored even if the sample matches; the write then goes through the
// ordinary revision-guarded commit (a missing or stale BaseRevision is rejected there,
// never bypassed). Ordinary same-hash checks, files still fully sampled (at or below
// the coverage bound) and the legacy hash bridge are untouched.
// sameSampleForcedWrite 判断“哈希一致”是否仍须按真正上传处理。超过 util.FileHashSampleCoverage
// 的文件只采样部分字节，不同内容可能得到同一哈希。用户显式解决冲突（保留本地 / 保留双份）
// 时，即使采样相同也必须把新字节真正写入；该写入走常规的版本令牌条件提交（缺失或过期的
// BaseRevision 在那里被拒绝，绝不绕过）。常规同哈希免传、仍被完整采样的文件（不超过覆盖
// 上限）与旧哈希桥接不受影响。
func sameSampleForcedWrite(baseline *dto.BaselineCommit, serverSize int64) bool {
	return baseline != nil && baseline.IsConflictResolved && serverSize > util.FileHashSampleCoverage
}

// reconcileContentEqual handles the case where the server and client agree on content.
// It only reconciles mtime and never writes content.
// reconcileContentEqual 处理服务端与客户端内容一致的情况：只对齐 mtime，不写内容。
func (s *fileService) reconcileContentEqual(ctx context.Context, uid int64, file *domain.File, params *dto.FileUpdateCheckRequest) (string, *dto.FileDTO) {
	fileDTO := s.domainToDTO(file)

	// Notify user to update mtime when user mtime is less than server mtime
	// 当用户 mtime 小于服务端 mtime 时，通知用户更新 mtime
	if params.Mtime < file.Mtime {
		return "UpdateMtime", fileDTO
	}
	if params.Mtime > file.Mtime {
		if err := s.fileRepo.UpdateMtime(ctx, params.Mtime, file.ID, uid); err != nil {
			// Non-critical update failed, log warning but do not block flow
			// 非关键更新失败，记录警告日志但不阻断流程
			zap.L().Warn("UpdateMtime failed for file",
				zap.Int64(logger.FieldUID, uid),
				zap.Int64("fileId", file.ID),
				zap.Int64("mtime", params.Mtime),
				zap.String(logger.FieldMethod, "FileService.UpdateCheck"),
				zap.Error(err),
			)
		}
	}
	return "", fileDTO
}

// realignLegacyLargeFileHash upgrades a stored legacy (>10MB head+tail) content hash to
// the three-segment hash the plugin now reports. It never skips an upload on a guess:
// the server rereads the payload on disk, and realigns only when
//
//  1. the stored hash is still the legacy hash of that same on-disk payload, and
//  2. the on-disk three-segment hash equals the hash the client just sent.
//
// Both hashes are sampled in a single pass. The DB write is a CAS on the old hash, so a
// concurrent upload that replaced the payload wins and this check falls back to the
// normal UpdateContent path.
// realignLegacyLargeFileHash 把库内旧版（>10MB 前+后 5MB）哈希升级为插件现在上报的
// 三分段哈希。绝不在猜测的前提下放过上传：服务端会真正重读磁盘实体文件，仅在
// 1) 库内旧哈希确实描述该实体文件，且 2) 实体文件的三分段哈希等于客户端哈希时
// 才就对升级。两种哈希在一次采样中一起算出；数据库写入以旧哈希为 CAS 条件，
// 并发上传换掉载荷时本次对齐失败，回退到正常 UpdateContent 流程。
func (s *fileService) realignLegacyLargeFileHash(ctx context.Context, uid int64, file *domain.File, params *dto.FileUpdateCheckRequest) (bool, error) {
	if params.ContentHash == "" || file.SavePath == "" {
		return false, nil
	}

	info, err := os.Stat(file.SavePath)
	if err != nil {
		return false, nil
	}
	// Only payloads that were sampled by both schemes can be bridged.
	// 只有两种口径都会采样的大文件才需要桥接。
	if !info.Mode().IsRegular() || info.Size() <= util.FileHashThreshold {
		return false, nil
	}

	diskCurrent, diskLegacy, err := util.EncodeHash32FileWithLegacy(file.SavePath)
	if err != nil {
		return false, err
	}

	// The stored row must still describe this payload under the legacy scheme.
	// 库内哈希必须仍是该实体文件的旧版哈希，说明行与磁盘载荷对应。
	if diskLegacy != file.ContentHash {
		return false, nil
	}
	// The client's new hash must match the payload actually on disk.
	// 客户端的新哈希必须等于磁盘实体文件的三分段哈希；内容真变了这里必然不等。
	if diskCurrent != params.ContentHash {
		return false, nil
	}

	ok, err := s.fileRepo.UpdateContentHashIfCurrent(ctx, file.ID, uid, file.ContentHash, diskCurrent)
	if err != nil {
		return false, err
	}
	if !ok {
		// The row changed concurrently; let the normal content path decide.
		// 该行已被并发改写，交给正常内容路径判定。
		return false, nil
	}

	file.ContentHash = diskCurrent
	zap.L().Info("legacy large-file content hash realigned",
		zap.Int64(logger.FieldUID, uid),
		zap.Int64("fileId", file.ID),
		zap.String(logger.FieldPath, file.Path),
		zap.Int64("size", info.Size()),
	)
	return true, nil
}

// UpdateOrCreate creates or modifies a file
// UpdateOrCreate 创建或修改文件
func (s *fileService) UpdateOrCreate(ctx context.Context, uid int64, params *dto.FileUpdateRequest, mtimeCheck bool) (bool, *dto.FileDTO, error) {
	// Use VaultService.MustGetID to retrieve VaultID
	// Use VaultService.MustGetID to retrieve VaultID
	// 使用 VaultService.MustGetID 获取 VaultID
	vaultID, err := s.vaultService.MustGetID(ctx, uid, params.Vault)
	if err != nil {
		return false, nil, err
	}

	type result struct {
		isNew bool
		dto   *dto.FileDTO
	}

	// Per-key mutex instead of singleflight.Do: singleflight would let a losing
	// concurrent caller silently skip its own write and reuse another caller's
	// result, dropping data. A keyed mutex serializes same-key calls while still
	// running every caller's closure exactly once.
	// 用按 key 的互斥锁替代 singleflight.Do：singleflight 会让并发中落败的调用方
	// 静默跳过自己的写入、直接复用另一个调用方的结果，导致数据丢失。按 key 的互斥锁
	// 让同一 key 的调用互相串行，但每个调用方的闭包都会真正执行一次。
	unlock := s.kmu.Lock(fileWriteLockKey(uid, vaultID, params.Path))
	defer unlock()

	updateOrCreate := func() (any, error) {
		var isNew bool
		file, _ := s.fileRepo.GetByPathHashAndPath(ctx, params.PathHash, params.Path, vaultID, uid)

		if file != nil {
			isNew = false
			// Check if content is consistent, excluding files marked as deleted
			// 检查内容是否一致,排除掉已被标记删除的文件
			forced := sameSampleForcedWrite(params.Baseline, file.Size)
			if mtimeCheck && !forced && file.Action != domain.FileActionDelete && file.Mtime == params.Mtime && file.ContentHash == params.ContentHash {
				return &result{isNew: isNew, dto: s.domainToDTO(file)}, nil
			}

			// If content is consistent but modification time is different, only update modification time
			// 检查内容是否一致但修改时间不同，则只更新修改时间（墓碑记录不走此分支，须经下方墓碑闸门）
			if mtimeCheck && !forced && file.Action != domain.FileActionDelete && file.Mtime < params.Mtime && file.ContentHash == params.ContentHash {
				err := s.fileRepo.UpdateActionMtime(ctx, domain.FileActionModify, params.Mtime, file.ID, uid)
				if err != nil {
					return nil, code.ErrorDBQuery.WithDetails(err.Error())
				}
				file.Mtime = params.Mtime
				// Log mtime-only update // 记录仅 mtime 变更日志
				if s.syncLogService != nil {
					s.syncLogService.Log(uid, vaultID, domain.SyncLogTypeFile, domain.SyncLogActionModify, "mtime", file.Path, file.PathHash, s.clientType, s.clientName, s.clientVer, file.Size)
				}
				if s.backupService != nil {
					safego.Go(zap.L(), func() { s.backupService.NotifyUpdated(uid) })
				}
				if s.gitSyncService != nil {
					go s.gitSyncService.NotifyUpdated(uid, vaultID)
				}
				if s.onVaultUpdated != nil {
					go s.onVaultUpdated(uid, vaultID)
				}
				return &result{isNew: isNew, dto: s.domainToDTO(file)}, nil
			}

			// 基线模式墓碑闸门：服务端墓碑不得被静默复活；只有用户明确选择恢复、且携带的
			// 令牌仍等于当前墓碑令牌时才允许条件复活。
			// Baseline tombstone gate: never silently revive a server tombstone; only an
			// explicit user choice carrying the tombstone's current revision may.
			if params.Baseline != nil && file.Action == domain.FileActionDelete {
				if !params.Baseline.IsConflictResolved {
					return nil, baselineConflictFromFile(dto.BaselineRejectRemoteDeleted, file)
				}
				if params.Baseline.BaseRevision == "" || params.Baseline.BaseRevision != file.Revision {
					return nil, baselineConflictFromFile(dto.BaselineRejectRevisionMoved, file)
				}
			}

			// Set action
			// 设置 action
			var action domain.FileAction
			if file.Action == domain.FileActionDelete {
				// 墓碑闸门（与笔记侧同一策略）：内容与墓碑一致的陈旧重报不得复活已删文件；
				// 内容不同按正常上传复活。
				if file.ContentHash == params.ContentHash && isStaleRevive(params.Mtime, params.Ctime, file.UpdatedTimestamp) {
					zap.L().Info("stale revive rejected",
						zap.Int64(logger.FieldUID, uid),
						zap.String(logger.FieldPath, file.Path),
						zap.Int64("mtime", params.Mtime),
						zap.Int64("ctime", params.Ctime),
						zap.Int64("deletedAt", file.UpdatedTimestamp),
						zap.String("clientName", s.clientName),
					)
					return nil, code.ErrorStaleReviveRejected
				}
				action = domain.FileActionCreate
			} else {
				action = domain.FileActionModify
			}

			// Update file
			// Update file
			// 更新文件
			file.VaultID = vaultID
			file.Path = params.Path
			file.PathHash = params.PathHash
			file.ContentHash = params.ContentHash
			file.SavePath = params.SavePath
			file.Size = params.Size
			file.Mtime = params.Mtime
			file.Ctime = params.Ctime
			file.Action = action
			file.Rename = 0
			// 复用墓碑行复活为存活记录时清掉“正文已清理”标记。
			// Clear the purged marker when a tombstone row is revived.
			file.ContentPurged = 0

			var updated *domain.File
			if params.Baseline != nil {
				// 有基线更新：仅当行仍带客户端确认的令牌时才原子写入；预检后被抢先改动
				// 则重新读取最新状态报冲突。
				// Baseline update: write atomically only while the row still carries the
				// client's revision; a concurrent change after the precheck becomes a conflict.
				if params.Baseline.BaseRevision == "" {
					return nil, baselineConflictFromFile(dto.BaselineRejectRevisionMoved, file)
				}
				ok, err := s.fileRepo.UpdateIfRevision(ctx, file, params.Baseline.BaseRevision, uid)
				if err != nil {
					return nil, code.ErrorDBQuery.WithDetails(err.Error())
				}
				if !ok {
					latest, _ := s.fileRepo.GetByPathHashAndPath(ctx, params.PathHash, params.Path, vaultID, uid)
					if latest == nil {
						latest = file
					}
					// 只有客户端带了可信内容基线时才能判定"双方都改了"；否则只能报令牌已移动。
					// Only a client that carried a trusted content baseline can be told
					// "both modified"; without one the honest reason is revision_changed.
					reason := dto.BaselineRejectRevisionMoved
					if params.Baseline.HasBase && latest.ContentHash != params.Baseline.BaseHash {
						reason = dto.BaselineRejectBothModified
					}
					return nil, baselineConflictFromFile(reason, latest)
				}
				updated, err = s.fileRepo.GetByID(ctx, file.ID, uid)
				if err != nil {
					return nil, code.ErrorDBQuery.WithDetails(err.Error())
				}
			} else {
				var err error
				updated, err = s.fileRepo.Update(ctx, file, uid)
				if err != nil {
					return nil, code.ErrorDBQuery.WithDetails(err.Error())
				}
			}

			// Log content modify // 记录内容变更日志
			if s.syncLogService != nil {
				s.syncLogService.Log(uid, vaultID, domain.SyncLogTypeFile, domain.SyncLogActionModify, "content,mtime", updated.Path, updated.PathHash, s.clientType, s.clientName, s.clientVer, updated.Size)
			}

			go s.CountSizeSum(context.Background(), vaultID, uid)
			safego.Go(zap.L(), func() {
				s.folderService.SyncResourceFID(context.Background(), uid, vaultID, nil, []int64{updated.ID})
			})
			if s.backupService != nil {
				safego.Go(zap.L(), func() { s.backupService.NotifyUpdated(uid) })
			}
			if s.gitSyncService != nil {
				go s.gitSyncService.NotifyUpdated(uid, vaultID)
			}
			if s.onVaultUpdated != nil {
				go s.onVaultUpdated(uid, vaultID)
			}
			return &result{isNew: isNew, dto: s.domainToDTO(updated)}, nil
		}

		// Create new file // 创建新文件
		isNew = true
		if params.Baseline != nil {
			if err := checkBaselineCreate(params.Baseline); err != nil {
				return nil, err
			}
		}
		newFile := &domain.File{
			VaultID:     vaultID,
			Path:        params.Path,
			PathHash:    params.PathHash,
			ContentHash: params.ContentHash,
			SavePath:    params.SavePath,
			Size:        params.Size,
			Mtime:       params.Mtime,
			Ctime:       params.Ctime,
			Action:      domain.FileActionCreate,
		}

		created, err := s.fileRepo.Create(ctx, newFile, uid)
		if err != nil {
			return nil, code.ErrorDBQuery.WithDetails(err.Error())
		}

		// Log create // 记录新建日志
		if s.syncLogService != nil {
			s.syncLogService.Log(uid, vaultID, domain.SyncLogTypeFile, domain.SyncLogActionCreate, "", created.Path, created.PathHash, s.clientType, s.clientName, s.clientVer, created.Size)
		}

		go s.CountSizeSum(context.Background(), vaultID, uid)
		safego.Go(zap.L(), func() {
			s.folderService.SyncResourceFID(context.Background(), uid, vaultID, nil, []int64{created.ID})
		})
		if s.backupService != nil {
			safego.Go(zap.L(), func() { s.backupService.NotifyUpdated(uid) })
		}
		if s.gitSyncService != nil {
			go s.gitSyncService.NotifyUpdated(uid, vaultID)
		}
		if s.onVaultUpdated != nil {
			go s.onVaultUpdated(uid, vaultID)
		}
		return &result{isNew: isNew, dto: s.domainToDTO(created)}, nil
	}

	val, err := updateOrCreate()
	if err != nil {
		return false, nil, err
	}

	res := val.(*result)
	return res.isNew, res.dto, nil
}

// Delete deletes a file
// Delete 删除文件
func (s *fileService) Delete(ctx context.Context, uid int64, params *dto.FileDeleteRequest) (*dto.FileDTO, error) {
	// Use VaultService.MustGetID to retrieve VaultID // 使用 VaultService.MustGetID 获取 VaultID
	vaultID, err := s.vaultService.MustGetID(ctx, uid, params.Vault)
	if err != nil {
		return nil, err
	}

	// 删除必须幂等（同 noteService.Delete）：对不存在/已删除的文件返回成功，
	// 否则客户端收到 "record not found" 后无限重试。
	// Delete must be idempotent: return success for missing/already-deleted files,
	// otherwise clients retry forever on "record not found".
	file, err := s.fileRepo.GetByPathHashAndPath(ctx, params.PathHash, params.Path, vaultID, uid)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			// 幂等：记录不存在 → 用请求参数构造成功 DTO（客户端按 path 匹配 pending）
			return &dto.FileDTO{Path: params.Path, PathHash: params.PathHash, Unchanged: true}, nil
		}
		return nil, err
	}

	if file.Action == domain.FileActionDelete {
		// 幂等：已是删除状态 → 不重复写库，直接返回
		res := s.domainToDTO(file)
		res.Unchanged = true
		return res, nil
	}

	// 基线模式实时删除：活跃行只有在客户端携带匹配的版本令牌（内容资源还需匹配
	// 内容哈希）时才能软删除，否则拒绝并报冲突，保持服务端活跃。
	// Baseline realtime delete: a live row may only be soft-deleted when the client
	// carries a matching revision (and matching content hash); otherwise reject with a
	// conflict and keep the server row live.
	if params.Baseline != nil {
		if err := checkBaselineDelete(params.Baseline, file.Revision, file.ContentHash, func(reason string) error {
			return baselineConflictFromFile(reason, file)
		}); err != nil {
			return nil, err
		}
	}

	// Update to deleted status // 更新为删除状态
	file.Action = domain.FileActionDelete
	file.Rename = 0

	var updated *domain.File
	if params.Baseline != nil {
		ok, err := s.fileRepo.UpdateIfRevision(ctx, file, params.Baseline.BaseRevision, uid)
		if err != nil {
			return nil, code.ErrorDBQuery.WithDetails(err.Error())
		}
		if !ok {
			latest, _ := s.fileRepo.GetByPathHashAndPath(ctx, params.PathHash, params.Path, vaultID, uid)
			return nil, baselineConflictFromFile(dto.SyncConflictReasonLocalDeleted, latest)
		}
		updated, err = s.fileRepo.GetByID(ctx, file.ID, uid)
		if err != nil {
			return nil, code.ErrorDBQuery.WithDetails(err.Error())
		}
	} else {
		var err error
		updated, err = s.fileRepo.Update(ctx, file, uid)
		if err != nil {
			return nil, code.ErrorDBQuery.WithDetails(err.Error())
		}
	}

	// Log soft delete // 记录软删除日志
	if s.syncLogService != nil {
		s.syncLogService.Log(uid, vaultID, domain.SyncLogTypeFile, domain.SyncLogActionSoftDelete, "", file.Path, file.PathHash, s.clientType, s.clientName, s.clientVer, file.Size)
	}

	go s.CountSizeSum(context.Background(), vaultID, uid)
	if s.backupService != nil {
		safego.Go(zap.L(), func() { s.backupService.NotifyUpdated(uid) })
	}
	if s.gitSyncService != nil {
		go s.gitSyncService.NotifyUpdated(uid, vaultID)
	}
	if s.onVaultUpdated != nil {
		go s.onVaultUpdated(uid, vaultID)
	}
	return s.domainToDTO(updated), nil
}

// Restore restores a file (from recycle bin)
// Restore 恢复文件（从回收站恢复）
func (s *fileService) Restore(ctx context.Context, uid int64, params *dto.FileRestoreRequest) (*dto.FileDTO, error) {
	// Use VaultService.MustGetID to retrieve VaultID // 使用 VaultService.MustGetID 获取 VaultID
	vaultID, err := s.vaultService.MustGetID(ctx, uid, params.Vault)
	if err != nil {
		return nil, err
	}

	// Calculate PathHash if not provided // 如果未提供，则计算 PathHash
	if params.PathHash == "" {
		params.PathHash = util.EncodeHash32(params.Path)
	}

	// Get file from recycle bin
	file, err := s.fileRepo.GetByPathHashAndPath(ctx, params.PathHash, params.Path, vaultID, uid)
	if err != nil {
		return nil, code.ErrorNoteNotFound
	}

	// Check if file is deleted // 检查文件是否已删除
	if file.Action != domain.FileActionDelete {
		return nil, code.ErrorNoteNotFound
	}

	// 正文已清理的墓碑或已手动清空回收站的条目不可恢复：恢复只会得到一个
	// 指向不存在文件的空记录。
	// Purged tombstones (or entries removed by a manual recycle clear) cannot be
	// restored: doing so would yield a record pointing at a missing payload.
	if file.ContentPurged != 0 || file.Rename == 2 {
		return nil, code.ErrorContentPurged
	}

	// Update to modified status and update modification time
	file.Action = domain.FileActionModify
	file.Mtime = time.Now().UnixMilli()
	file.Rename = 0
	file.ContentPurged = 0

	updated, err := s.fileRepo.Update(ctx, file, uid)
	if err != nil {
		return nil, code.ErrorDBQuery.WithDetails(err.Error())
	}

	// Log restore // 记录恢复日志
	if s.syncLogService != nil {
		s.syncLogService.Log(uid, vaultID, domain.SyncLogTypeFile, domain.SyncLogActionRestore, "", updated.Path, updated.PathHash, s.clientType, s.clientName, s.clientVer, updated.Size)
	}

	go s.CountSizeSum(context.Background(), vaultID, uid)
	if s.backupService != nil {
		safego.Go(zap.L(), func() { s.backupService.NotifyUpdated(uid) })
	}
	if s.gitSyncService != nil {
		go s.gitSyncService.NotifyUpdated(uid, vaultID)
	}
	if s.onVaultUpdated != nil {
		go s.onVaultUpdated(uid, vaultID)
	}
	return s.domainToDTO(updated), nil
}

// List retrieves file list
// List 获取文件列表
func (s *fileService) List(ctx context.Context, uid int64, params *dto.FileListRequest, pager *app.Pager) ([]*dto.FileDTO, int, error) {
	// Use VaultService.MustGetID to retrieve VaultID
	// Use VaultService.MustGetID to retrieve VaultID
	// 使用 VaultService.MustGetID 获取 VaultID
	vaultID, err := s.vaultService.MustGetID(ctx, uid, params.Vault)
	if err != nil {
		return nil, 0, err
	}

	files, err := s.fileRepo.List(ctx, vaultID, pager.Page, pager.PageSize, uid, params.Keyword, params.IsRecycle, params.SortBy, params.SortOrder)
	if err != nil {
		return nil, 0, code.ErrorDBQuery.WithDetails(err.Error())
	}

	count, err := s.fileRepo.ListCount(ctx, vaultID, uid, params.Keyword, params.IsRecycle)
	if err != nil {
		return nil, 0, code.ErrorDBQuery.WithDetails(err.Error())
	}

	var result []*dto.FileDTO
	for _, f := range files {
		result = append(result, s.domainToDTO(f))
	}

	return result, int(count), nil
}

// ListByLastTime retrieves files updated after lastTime
// ListByLastTime 获取在 lastTime 之后更新的文件
func (s *fileService) ListByLastTime(ctx context.Context, uid int64, params *dto.FileSyncRequest) ([]*dto.FileDTO, error) {
	// Use VaultService.MustGetID to retrieve VaultID
	// Use VaultService.MustGetID to retrieve VaultID
	// 使用 VaultService.MustGetID 获取 VaultID
	vaultID, err := s.vaultService.MustGetID(ctx, uid, params.Vault)
	if err != nil {
		return nil, err
	}

	files, err := s.fileRepo.ListByUpdatedTimestamp(ctx, params.LastTime, vaultID, uid)
	if err != nil {
		return nil, code.ErrorDBQuery.WithDetails(err.Error())
	}

	var results []*dto.FileDTO
	cacheList := make(map[string]bool)
	for _, file := range files {
		if cacheList[file.Path] {
			continue
		}
		results = append(results, s.domainToDTO(file))
		cacheList[file.Path] = true
	}

	return results, nil
}

// GetPathsMetaBatch 按完整路径批量获取附件元数据（含所有状态）。
func (s *fileService) GetPathsMetaBatch(ctx context.Context, uid int64, vault string, paths []string) (map[string]*dto.FileDTO, error) {
	result := make(map[string]*dto.FileDTO, len(paths))
	if len(paths) == 0 {
		return result, nil
	}

	vaultID, err := s.vaultService.MustGetID(ctx, uid, vault)
	if err != nil {
		return nil, err
	}

	metaMap, err := s.fileRepo.ListByPathsMeta(ctx, paths, vaultID, uid)
	if err != nil {
		return nil, code.ErrorDBQuery.WithDetails(err.Error())
	}

	for path, f := range metaMap {
		result[path] = s.domainToDTO(f)
	}
	return result, nil
}

// CountSizeSum counts total number and total size of files in a vault
// CountSizeSum 统计 vault 中文件总数与总大小
func (s *fileService) CountSizeSum(ctx context.Context, vaultID int64, uid int64) error {
	key := fmt.Sprintf("%d_%d", uid, vaultID)

	// Debounce: 10 seconds delay. If a new request comes within 10s, reset the timer.
	// 防抖：10秒延迟。如果10秒内有新请求，重置计时器。
	if timerOld, ok := s.countTimers.Load(key); ok {
		if t, ok := timerOld.(*time.Timer); ok {
			t.Stop()
		}
	}

	timer := time.AfterFunc(10*time.Second, func() {
		defer s.countTimers.Delete(key)

		// Use singleflight to ensure only one actual DB query runs for same key even if debounce period ends simultaneously
		// 使用 singleflight 确保即使防抖期同时结束，同一 key 也只有一个真实的 DB 查询
		s.sf.Do(key, func() (any, error) {
			result, err := s.fileRepo.CountSizeSum(context.Background(), vaultID, uid)
			if err != nil {
				return nil, code.ErrorDBQuery.WithDetails(err.Error())
			}
			// Update vault stats, and removed the nested SyncResourceFID call
			// 更新仓库统计，并移除了嵌套的 SyncResourceFID 调用
			return nil, s.vaultService.UpdateFileStats(context.Background(), result.Size, result.Count, vaultID, uid)
		})
	})

	s.countTimers.Store(key, timer)
	return nil
}

// Cleanup cleans up expired soft-deleted files
// Cleanup 清理过期的软删除文件
func (s *fileService) Cleanup(ctx context.Context, uid int64) error {
	if s.config == nil {
		return nil
	}
	retentionTimeStr := s.config.App.SoftDeleteRetentionTime
	if retentionTimeStr == "" || retentionTimeStr == "0" {
		return nil
	}

	retentionDuration, err := util.ParseDuration(retentionTimeStr)
	if err != nil {
		return err
	}

	if retentionDuration <= 0 {
		return nil
	}

	cutoffTime := time.Now().Add(-retentionDuration).UnixMilli()
	return s.fileRepo.PurgeContentByTime(ctx, cutoffTime, uid)
}

// CleanupByTime releases stored payloads of expired attachment tombstones for all users
// by cutoff time, keeping the lightweight metadata rows.
// CleanupByTime 按截止时间清理所有用户的过期软删除附件载荷，保留轻量墓碑元数据行。
func (s *fileService) CleanupByTime(ctx context.Context, cutoffTime int64) error {
	return s.fileRepo.PurgeContentByTimeAll(ctx, cutoffTime)
}

// GetContent retrieves raw content of note or attachment file
// GetContent 获取笔记或附件文件的原始内容
// Return value description:
// 返回值说明:
//   - []byte: Raw file data // 文件原始数据
//   - string: MIME type (Content-Type) // MIME 类型 (Content-Type)
//   - int64: mtime (Last-Modified) // mtime (Last-Modified)
//   - string: etag (Content-Hash) // etag (Content-Hash)
//   - error: Error on failure // 出错时返回错误
func (s *fileService) GetContent(ctx context.Context, uid int64, params *dto.FileGetRequest) (io.ReadCloser, string, int64, string, error) {
	// 1. Get vault ID
	// 1. 获取仓库 ID
	vaultID, err := s.vaultService.MustGetID(ctx, uid, params.Vault)
	if err != nil {
		return nil, "", 0, "", err
	}

	// 2. Confirm path hash
	// 2. 确认路径哈希
	pathHash := params.PathHash
	if pathHash == "" {
		pathHash = util.EncodeHash32(params.Path)
	}

	// 4. Attempt to get from File table (attachment/binary file)
	// 4. 尝试从 File 表获取 (附件/二进制文件)
	if s.fileRepo != nil {
		file, err := s.fileRepo.GetByPathHashAndPath(ctx, pathHash, params.Path, vaultID, uid)
		if err == nil && file != nil {
			// Check IsRecycle support
			// 检查回收站标识支持
			if params.IsRecycle {
				if file.Action != domain.FileActionDelete {
					return nil, "", 0, "", code.ErrorFileNotFound
				}
			} else {
				if file.Action == domain.FileActionDelete {
					return nil, "", 0, "", code.ErrorFileNotFound
				}
			}

			// 正文已清理的墓碑没有可下载内容：明确报“已清理”而不是磁盘读取失败。
			// A purged tombstone has no payload: report "purged" instead of a disk read error.
			if file.ContentPurged != 0 || file.Rename == 2 {
				return nil, "", 0, "", code.ErrorContentPurged
			}

			// Identify file MIME type
			// 识别文件 MIME 类型
			ext := filepath.Ext(params.Path)
			contentType := mime.TypeByExtension(ext)
			if contentType == "" {
				contentType = "application/octet-stream"
			}

			// Use file's content hash as ETag from DB if available
			// 使用 DB 中的 ContentHash 作为 ETag
			etag := file.ContentHash
			if etag == "" {
				etag = file.PathHash
			}

			// Open file for streaming
			// 打开文件用于流式传输
			f, err := os.Open(file.SavePath)
			if err != nil {
				return nil, "", 0, "", code.ErrorFileReadFailed.WithDetails(err.Error())
			}

			return f, contentType, file.Mtime, etag, nil
		}
	}

	return nil, "", 0, "", code.ErrorNoteNotFound
}

// GetContentInfo retrieves file metadata and path for zero-copy download
// GetContentInfo 获取文件的元数据和路径，用于零拷贝下载
func (s *fileService) GetContentInfo(ctx context.Context, uid int64, params *dto.FileGetRequest) (string, string, int64, string, string, string, *os.File, error) {
	// 1. Get vault ID
	// 1. 获取仓库 ID
	vaultID, err := s.vaultService.MustGetID(ctx, uid, params.Vault)
	if err != nil {
		return "", "", 0, "", "", "", nil, err
	}

	// 2. Confirm path hash
	// 2. 确认路径哈希
	pathHash := params.PathHash
	if pathHash == "" {
		pathHash = util.EncodeHash32(params.Path)
	}

	if s.fileRepo == nil {
		return "", "", 0, "", "", "", nil, code.ErrorNoteNotFound
	}

	// lookup 查库并做回收站/墓碑/版本核对，返回待下载的附件信息。
	// lookup loads the attachment row and applies the recycle-bin / purged-tombstone /
	// revision checks, returning the metadata needed to serve it.
	type info struct {
		savePath, contentType, etag, fileName, revision string
		mtime                                            int64
	}
	lookup := func() (*info, error) {
		// 3. Attempt to get from File table
		// 3. 尝试从 File 表获取
		file, err := s.fileRepo.GetByPathHashAndPath(ctx, pathHash, params.Path, vaultID, uid)
		if errors.Is(err, domain.ErrAmbiguousPathHash) {
			return nil, err
		}

		// Fallback: if exact hash not found and path has no "/", try filename suffix match
		// 回退：若精确 hash 未命中，且 path 不含 "/"（纯文件名），则按文件名后缀模糊查找
		if (err != nil || file == nil) && !strings.Contains(params.Path, "/") {
			file, err = s.fileRepo.GetByPathLike(ctx, params.Path, vaultID, uid)
		}
		if err != nil || file == nil {
			return nil, code.ErrorNoteNotFound
		}

		// Check IsRecycle support
		// 检查回收站标识支持
		if params.IsRecycle {
			if file.Action != domain.FileActionDelete {
				return nil, code.ErrorFileNotFound
			}
		} else {
			if file.Action == domain.FileActionDelete {
				return nil, code.ErrorFileNotFound
			}
		}
		// 正文已清理的墓碑没有可下载内容：明确报“已清理”而不是磁盘读取失败。
		// A purged tombstone has no payload: report "purged" instead of a disk read error.
		if file.ContentPurged != 0 || file.Rename == 2 {
			return nil, code.ErrorContentPurged
		}

		// 分片下载钉版本：带 rangeRevision 的请求必须命中所见的同一服务端状态。
		// 严格相等，不做前缀/大小写宽松匹配；不等即报错，由接口层回 412。
		// Pin chunked downloads to one revision: a request carrying rangeRevision must land on
		// the exact server state it saw. Strict equality only; any mismatch is an error the
		// handler maps to 412.
		if params.RangeRevision != "" && params.RangeRevision != file.Revision {
			return nil, ErrRangeRevisionMismatch
		}

		// Identify file MIME type
		// 识别文件 MIME 类型
		ext := filepath.Ext(file.Path)
		contentType := mime.TypeByExtension(ext)
		if contentType == "" {
			contentType = "application/octet-stream"
		}

		// Use file's content hash as ETag
		etag := file.ContentHash
		if etag == "" {
			etag = file.PathHash
		}

		return &info{
			savePath:    file.SavePath,
			contentType: contentType,
			mtime:       file.Mtime,
			etag:        etag,
			fileName:    filepath.Base(file.Path),
			revision:    file.Revision,
		}, nil
	}

	// 不带 rangeRevision 的旧请求：不持锁、不开文件，沿用旧行为。
	// Legacy request without rangeRevision: no lock, no file handle, original behaviour.
	if params.RangeRevision == "" {
		in, err := lookup()
		if err != nil {
			return "", "", 0, "", "", "", nil, err
		}
		return in.savePath, in.contentType, in.mtime, in.etag, in.fileName, in.revision, nil, nil
	}

	// 带 rangeRevision：查库、版本核对、os.Open 全部放进与 UpdateOrCreate 同一把按路径互斥锁内。
	// 上传落盘是在该锁内 os.Rename 顶替 file.dat；读侧与之互斥后，rename 不可能插在
	// “查到 revision”与“打开文件”之间——要么打开的就是查到版本那份 inode，要么查到的已是新
	// revision 而请求因不匹配得到 412。锁的 key 必须与写侧完全一致。
	// With rangeRevision: load, revision check and os.Open all run inside the same per-path
	// mutex UpdateOrCreate holds. Uploads rename file.dat into place under that lock, so the
	// rename can never slip between "saw revision X" and "opened the file": either the opened
	// handle is the inode of revision X, or the row now carries a new revision and the request
	// gets 412. The key must match the write side exactly.
	unlock := s.kmu.Lock(fileWriteLockKey(uid, vaultID, params.Path))
	defer unlock()

	in, err := lookup()
	if err != nil {
		return "", "", 0, "", "", "", nil, err
	}

	f, err := os.Open(in.savePath)
	if err != nil {
		return "", "", 0, "", "", "", nil, err
	}
	return in.savePath, in.contentType, in.mtime, in.etag, in.fileName, in.revision, f, nil
}

// ResolveEmbedLinks resolves local file links in note content
// ResolveEmbedLinks 解析笔记内容中的本地文件链接
func (s *fileService) ResolveEmbedLinks(ctx context.Context, uid int64, vaultName string, notePath string, content string) (map[string]string, error) {
	// Use VaultService.MustGetID to retrieve VaultID
	// 使用 VaultService.MustGetID 获取 VaultID
	vaultID, err := s.vaultService.MustGetID(ctx, uid, vaultName)
	if err != nil {
		return nil, err
	}

	rawRefs := extractSharedNoteFileRefs(content)
	resultMap := make(map[string]string, len(rawRefs))
	for _, rawRef := range rawRefs {
		file, err := s.resolveNoteFileReference(ctx, uid, vaultID, notePath, rawRef)
		if err != nil {
			return nil, err
		}
		if file != nil {
			resultMap[rawRef] = file.Path
		}
	}

	return resultMap, nil
}

func (s *fileService) resolveNoteFileReference(ctx context.Context, uid int64, vaultID int64, notePath string, rawRef string) (*domain.File, error) {
	ref := strings.TrimSpace(rawRef)
	if !isLocalSharePath(ref) {
		return nil, nil
	}

	for _, candidate := range buildSharePathCandidates(notePath, ref) {
		file, err := s.fileRepo.GetByPath(ctx, candidate, vaultID, uid)
		if err == nil && file != nil && file.Action != domain.FileActionDelete {
			return file, nil
		}
	}

	normalizedRef := normalizeShareVaultPath(ref)
	if normalizedRef != "" && !strings.Contains(normalizedRef, "/") {
		file, err := s.fileRepo.GetByPathLike(ctx, normalizedRef, vaultID, uid)
		if err == nil && file != nil && file.Action != domain.FileActionDelete {
			return file, nil
		}
	}

	return nil, nil
}

// Sync syncs files (alias for ListByLastTime, used for WebSocket sync)
// Sync 同步文件（ListByLastTime 的别名，用于 WebSocket 同步）
func (s *fileService) Sync(ctx context.Context, uid int64, params *dto.FileSyncRequest) ([]*dto.FileDTO, error) {
	return s.ListByLastTime(ctx, uid, params)
}

// UploadCheck checks file upload (alias for UpdateCheck, used for WebSocket upload check)
// UploadCheck 检查文件上传（UpdateCheck 的别名，用于 WebSocket 上传检查）
func (s *fileService) UploadCheck(ctx context.Context, uid int64, params *dto.FileUpdateCheckRequest) (string, *dto.FileDTO, error) {
	return s.UpdateCheck(ctx, uid, params)
}

// UploadComplete completes file upload (alias for UpdateOrCreate, used for WebSocket upload completion)
// UploadComplete 完成文件上传（UpdateOrCreate 的别名，用于 WebSocket 上传完成）
func (s *fileService) UploadComplete(ctx context.Context, uid int64, params *dto.FileUpdateRequest) (bool, *dto.FileDTO, error) {
	return s.UpdateOrCreate(ctx, uid, params, true)
}

// Rename renames a file
// Rename 重命名文件
func (s *fileService) Rename(ctx context.Context, uid int64, params *dto.FileRenameRequest) (*dto.FileDTO, *dto.FileDTO, error) {
	vaultID, err := s.vaultService.MustGetID(ctx, uid, params.Vault)
	if err != nil {
		return nil, nil, err
	}

	newPath := strings.Trim(params.Path, "/")
	newPathHash := params.PathHash
	if newPathHash == "" {
		newPathHash = util.EncodeHash32(newPath)
	}

	oldPath := strings.Trim(params.OldPath, "/")
	oldPathHash := params.OldPathHash
	if oldPathHash == "" {
		oldPathHash = util.EncodeHash32(oldPath)
	}

	key := fmt.Sprintf("rename_%d_%d_%q_%q", uid, vaultID, oldPath, newPath)
	type result struct {
		oldFile *dto.FileDTO
		newFile *dto.FileDTO
	}

	val, err, _ := s.sf.Do(key, func() (any, error) {
		// 1. Check if target path has valid file
		// 1. 判断目标路径是否存在有效文件
		existFile, _ := s.fileRepo.GetByPathHashAndPath(ctx, newPathHash, newPath, vaultID, uid)
		if existFile != nil && existFile.Action != domain.FileActionDelete {
			return nil, code.ErrorFileExist
		}

		// 2. Get old file
		// 2. Get old file
		// 2. 获取旧文件
		f, err := s.fileRepo.GetByPathHashAndPath(ctx, oldPathHash, oldPath, vaultID, uid)
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil, code.ErrorFileNotFound
			}
			return nil, code.ErrorDBQuery.WithDetails(err.Error())
		}
		// 墓碑行优先级（与 noteService.Delete eba76c4d 同理）：目录移动/反复移动后
		// 同一 path_hash 常同时存在 rename 墓碑行与活跃行，GetByPathHash 是无 ORDER BY
		// 的 First()，命中哪行不确定。命中墓碑行时会把陈旧的 ContentHash/SavePath/Size
		// 复制进新路径行——新行指向错误内容，其它端下载到张冠李戴的附件（#312）。
		// 命中墓碑行时回退列出全部行，优先取活跃行；全是墓碑行则维持原行为（再标记一次无害）。
		// Tombstone priority (same rationale as noteService.Delete eba76c4d): after folder
		// moves / repeated moves the same path_hash often holds both a rename tombstone and
		// a live row, and GetByPathHash is an unordered First() — which row it hits is
		// nondeterministic. Hitting the tombstone copies its stale ContentHash/SavePath/Size
		// into the new-path row, pointing it at the wrong content (#312). On a tombstone hit,
		// fall back to listing all rows and prefer the live one; all-tombstone keeps the old
		// behavior (re-marking is harmless).
		if f.Action == domain.FileActionDelete {
			rows, lerr := s.fileRepo.ListByPathHashAndPath(ctx, oldPathHash, oldPath, vaultID, uid)
			if lerr != nil {
				return nil, code.ErrorDBQuery.WithDetails(lerr.Error())
			}
			for _, row := range rows {
				if row.Action != domain.FileActionDelete {
					f = row
					break
				}
			}
		}

		// 3. Mark old file as deleted
		// 3. Mark old file as deleted
		// 3. 标记旧文件删除
		f.Action = domain.FileActionDelete
		f.Rename = 1
		f.UpdatedTimestamp = timex.Now().UnixMilli()
		oldFile, err := s.fileRepo.Update(ctx, f, uid)
		if err != nil {
			return nil, code.ErrorDBQuery.WithDetails(err.Error())
		}

		// 4. Create new or reuse file record
		// 4. 新建或复用文件记录
		var newFileCreated *domain.File
		if existFile != nil {
			// 复用已删除的记录
			existFile.Action = domain.FileActionCreate
			existFile.Rename = 0 // Reset rename flag to ensure correct file count statistics
			// 复用墓碑行作为重命名目标时同样要清除“正文已清理”标记。
			// Reusing a tombstone row as the rename target must clear the purged marker too.
			existFile.ContentPurged = 0
			existFile.Path = newPath
			existFile.PathHash = newPathHash
			newPathDir := ""
			if idx := strings.LastIndex(newPath, "/"); idx >= 0 {
				newPathDir = newPath[:idx]
			}
			existFile.FID, _ = s.folderService.EnsurePathFID(ctx, uid, vaultID, newPathDir)
			existFile.ContentHash = f.ContentHash
			existFile.SavePath = f.SavePath
			existFile.Size = f.Size
			existFile.Mtime = f.Mtime // Preserve original mtime // 保留原始修改时间
			existFile.UpdatedTimestamp = timex.Now().UnixMilli()
			newFileCreated, err = s.fileRepo.Update(ctx, existFile, uid)
		} else {
			// 创建新记录
			newFile := &domain.File{
				VaultID:          vaultID,
				Action:           domain.FileActionCreate,
				Path:             newPath,
				PathHash:         newPathHash,
				FID:              f.FID,
				Ctime:            f.Ctime,
				Mtime:            f.Mtime, // Preserve original mtime // 保留原始修改时间
				UpdatedTimestamp: timex.Now().UnixMilli(),
				ContentHash:      f.ContentHash,
				SavePath:         f.SavePath,
				Size:             f.Size,
			}
			newPathDir := ""
			if idx := strings.LastIndex(newPath, "/"); idx >= 0 {
				newPathDir = newPath[:idx]
			}
			// 确保 FID 正确
			newFile.FID, _ = s.folderService.EnsurePathFID(ctx, uid, vaultID, newPathDir)
			newFileCreated, err = s.fileRepo.Create(ctx, newFile, uid)
		}

		if err != nil {
			return nil, code.ErrorDBQuery.WithDetails(err.Error())
		}

		// Log rename // 记录重命名日志
		if s.syncLogService != nil {
			s.syncLogService.Log(uid, vaultID, domain.SyncLogTypeFile, domain.SyncLogActionRename, "path", newFileCreated.Path, newFileCreated.PathHash, s.clientType, s.clientName, s.clientVer, newFileCreated.Size)
		}

		// 修正目录FID
		safego.Go(zap.L(), func() {
			s.folderService.SyncResourceFID(context.Background(), uid, vaultID, nil, []int64{newFileCreated.ID})
		})
		if err := s.folderService.CleanupEmptyAncestors(ctx, uid, vaultID, oldPath); err != nil {
			zap.L().Warn("fileService.Rename: cleanup empty ancestor folders failed",
				zap.Int64("uid", uid),
				zap.Int64("vaultID", vaultID),
				zap.String("oldPath", oldPath),
				zap.Error(err),
			)
		}

		if s.backupService != nil {
			safego.Go(zap.L(), func() { s.backupService.NotifyUpdated(uid) })
		}
		if s.gitSyncService != nil {
			go s.gitSyncService.NotifyUpdated(uid, vaultID)
		}
		if s.onVaultUpdated != nil {
			go s.onVaultUpdated(uid, vaultID)
		}

		return &result{oldFile: s.domainToDTO(oldFile), newFile: s.domainToDTO(newFileCreated)}, nil
	})

	if err != nil {
		return nil, nil, err
	}

	res := val.(*result)
	return res.oldFile, res.newFile, nil
}

// WithClient sets client info, returns new FileService instance
// WithClient 设置客户端信息，返回新 FileService 实例
func (s *fileService) WithClient(clientType, name, version string) FileService {
	return &fileService{
		fileRepo:       s.fileRepo,
		noteRepo:       s.noteRepo,
		vaultService:   s.vaultService,
		folderService:  s.folderService,
		syncLogService: s.syncLogService,
		sf:             s.sf,
		kmu:            s.kmu,
		clientType:     clientType,
		clientName:     name,
		clientVer:      version,
		config:         s.config,
		backupService:  s.backupService,
		gitSyncService: s.gitSyncService,
		onVaultUpdated: s.onVaultUpdated,
		countTimers:    s.countTimers, // Share the same timer map // 共享同一个计时器 map
	}
}

// RecycleClear 清理回收站
func (s *fileService) RecycleClear(ctx context.Context, uid int64, params *dto.FileRecycleClearRequest) error {
	vaultID, err := s.vaultService.MustGetID(ctx, uid, params.Vault)
	if err != nil {
		return err
	}

	if params.Path != "" && params.PathHash == "" {
		params.PathHash = util.EncodeHash32(params.Path)
	}

	// Capture items to be deleted for detailed logging
	// 捕获待删除的项目以便进行详细日志记录
	var filesToDelete []*domain.File
	if params.PathHash != "" {
		file, _ := s.fileRepo.GetByPathHashAndPath(ctx, params.PathHash, params.Path, vaultID, uid)
		if file != nil {
			filesToDelete = append(filesToDelete, file)
			if params.Path == "" {
				params.Path = file.Path
			}
		}
	} else {
		// Clear all: retrieve all files in recycle bin (using a large page size)
		// 清理全部：获取回收站中的所有文件（使用较大的分页限制）
		filesToDelete, _ = s.fileRepo.List(ctx, vaultID, 1, 10000, uid, "", true, "", "")
	}

	err = s.fileRepo.RecycleClear(ctx, params.Path, params.PathHash, vaultID, uid)
	if err != nil {
		return code.ErrorDBQuery.WithDetails(err.Error())
	}

	// Log permanent delete for each item // 为每一项记录彻底删除日志
	if s.syncLogService != nil {
		for _, f := range filesToDelete {
			s.syncLogService.Log(uid, vaultID, domain.SyncLogTypeFile, domain.SyncLogActionDelete, "", f.Path, f.PathHash, s.clientType, s.clientName, s.clientVer, f.Size)
		}
	}

	go s.CountSizeSum(context.Background(), vaultID, uid)
	return nil
}

// CleanDuplicateFiles 清理重复的文件记录
func (s *fileService) CleanDuplicateFiles(ctx context.Context, uid int64, vaultID int64) error {
	// 获取所有文件（包含已删除，以便全局去重）
	files, err := s.fileRepo.ListByUpdatedTimestamp(ctx, 0, vaultID, uid)
	if err != nil {
		return err
	}

	// Group by Path
	// 按 Path 分组
	grouped := make(map[string][]*domain.File)
	for _, f := range files {
		grouped[f.Path] = append(grouped[f.Path], f)
	}

	for _, list := range grouped {
		if len(list) <= 1 {
			continue
		}

		// 保留规则：
		// 1. 优先保留 Action != delete 的记录
		// 2. 如果有多个活跃记录，保留 UpdatedTimestamp 最大（最新）的一条
		// 3. 如果时间戳一致，保留 ID 最大的记录

		var bestFile *domain.File
		for _, f := range list {
			if bestFile == nil {
				bestFile = f
				continue
			}

			// 比较逻辑
			isBetter := false
			if f.Action != domain.FileActionDelete && bestFile.Action == domain.FileActionDelete {
				isBetter = true
			} else if f.Action == bestFile.Action {
				if f.UpdatedTimestamp > bestFile.UpdatedTimestamp {
					isBetter = true
				} else if f.UpdatedTimestamp == bestFile.UpdatedTimestamp && f.ID > bestFile.ID {
					isBetter = true
				}
			}

			if isBetter {
				bestFile = f
			}
		}

		// 删除非 bestFile 的所有记录
		for _, f := range list {
			if f.ID != bestFile.ID {
				// 清除 singleflight 缓存，防止残留
				s.sf.Forget(fmt.Sprintf("update_or_create_%d_%d_%s", uid, vaultID, f.PathHash))
				s.sf.Forget(fmt.Sprintf("rename_%d_%d_%s", uid, vaultID, f.PathHash))

				_ = s.fileRepo.Delete(ctx, f.ID, uid)
			}
		}
	}

	return nil
}

// CleanDuplicateFilesAll 清理所有用户的重复文件记录
func (s *fileService) CleanDuplicateFilesAll(ctx context.Context) error {
	uids, err := s.userRepo.GetAllUIDs(ctx)
	if err != nil {
		return err
	}

	for _, uid := range uids {
		vaults, err := s.vaultService.List(ctx, uid)
		if err != nil {
			continue
		}
		for _, vault := range vaults {
			_ = s.CleanDuplicateFiles(ctx, uid, vault.ID)
		}
	}
	return nil
}

// Verify fileService implements FileService interface
// 确保 fileService 实现了 FileService interface
var _ FileService = (*fileService)(nil)
