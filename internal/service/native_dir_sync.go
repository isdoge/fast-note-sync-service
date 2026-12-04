package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/haierkeys/fast-note-sync-service/internal/domain"
	"github.com/haierkeys/fast-note-sync-service/internal/dto"
	"github.com/haierkeys/fast-note-sync-service/pkg/code"
	"github.com/haierkeys/fast-note-sync-service/pkg/util"
	"go.uber.org/zap"
	"gorm.io/gorm"
)

// nativeDirPlanRenameSkipped marks the delete/upload pair that was folded into
// one rename action.
// nativeDirPlanRenameSkipped 标记已折叠为重命名动作的删除/上传对。
const nativeDirPlanRenameSkipped = "rename_skipped"

// errNativeDirGuardPaused signals that the deletion guard paused the mapping.
// errNativeDirGuardPaused 表示删除保护已暂停该映射。
type errNativeDirGuardPaused struct {
	Reason string
}

func (e *errNativeDirGuardPaused) Error() string { return e.Reason }

// reconcileMapping runs one full two-phase reconcile under the runtime lock.
// reconcileMapping 在运行时锁内执行一次完整的两阶段对账。
func (s *nativeDirService) reconcileMapping(ctx context.Context, m *domain.NativeDirMapping) (*dto.NativeDirectoryScanPreview, error) {
	rt := s.getRuntime(m.ID)
	if rt == nil {
		return nil, nil
	}
	rt.reconcileMu.Lock()
	defer rt.reconcileMu.Unlock()
	return s.reconcileLocked(ctx, m, rt)
}

// reconcileLocked is the authoritative reconcile: read the real state from both
// sides, compute the plan, apply the deletion guard, then apply the plan.
// reconcileLocked 是权威对账：读取双方真实状态、计算计划、执行删除保护，再应用计划。
func (s *nativeDirService) reconcileLocked(ctx context.Context, m *domain.NativeDirMapping, rt *nativeDirRuntime) (*dto.NativeDirectoryScanPreview, error) {
	if !s.cfg().EnabledValue() || !m.Enabled || !m.Initialized || m.Status == domain.NativeDirStatusPaused {
		return nil, nil
	}
	if rt == nil || rt.isStopped() {
		return nil, nil
	}
	rt.reconciling.Add(1)
	defer rt.reconciling.Add(-1)

	if err := s.verifyMountAndMarker(ctx, m, rt); err != nil {
		return nil, err
	}

	m.Status = domain.NativeDirStatusRunning
	_ = s.repo.UpdateMapping(ctx, m)

	server, err := s.collectServerInventory(ctx, m)
	if err != nil {
		s.setStatus(ctx, m, domain.NativeDirStatusError, err.Error())
		return nil, err
	}
	local, total, err := s.collectLocalInventory(m)
	if err != nil {
		s.setStatus(ctx, m, domain.NativeDirStatusError, err.Error())
		return nil, err
	}
	s.realignLegacyNoteHashes(ctx, m, server, local, true)
	items, err := s.loadItems(ctx, m.ID)
	if err != nil {
		s.setStatus(ctx, m, domain.NativeDirStatusError, err.Error())
		return nil, err
	}
	plan, err := s.buildPlan(ctx, m, server, local, items)
	if err != nil {
		s.setStatus(ctx, m, domain.NativeDirStatusError, err.Error())
		return nil, err
	}
	baselineCount := 0
	for _, it := range items {
		if it != nil && it.Kind != domain.NativeDirKindFolder && it.BaseHash != "" {
			baselineCount++
		}
	}
	plan.Total = total
	if baselineCount > plan.Total {
		plan.Total = baselineCount
	}
	detectRenameActions(plan)

	if err := s.applyDeletionGuard(ctx, m, plan, rt); err != nil {
		return nil, err
	}

	applied, failures := s.applyPlan(ctx, m, rt, plan)
	if len(failures) > 0 {
		msg := summarizeNativeDirFailures(failures)
		s.setStatus(ctx, m, domain.NativeDirStatusError, msg)
		s.logger.Warn("native directory: reconcile finished with failures",
			zap.Uint64("mappingId", m.ID), zap.Int("applied", applied), zap.String("error", msg))
		return nativeDirPlanPreview(plan), fmt.Errorf("native directory: %s", msg)
	}

	now := time.Now()
	m.LastSyncAt = now.UnixMilli()
	m.LastScanAt = now.UnixMilli()
	m.LastError = ""
	m.Status = domain.NativeDirStatusIdle
	if err := s.repo.UpdateMapping(ctx, m); err != nil {
		s.logger.Warn("native directory: persist mapping after reconcile failed", zap.Uint64("mappingId", m.ID), zap.Error(err))
	}
	_ = s.repo.PurgeFinishedTasks(ctx, m.ID)
	return nativeDirPlanPreview(plan), nil
}

func summarizeNativeDirFailures(failures []error) string {
	if len(failures) == 1 {
		return failures[0].Error()
	}
	return fmt.Sprintf("%d actions failed: %v", len(failures), failures[0])
}

// applyDeletionGuard pauses the mapping before any destructive action when the
// planned deletions exceed the configured absolute or relative limit.
// applyDeletionGuard 在计划的删除数超过配置的绝对或相对上限时，先于任何破坏性
// 动作暂停映射。
func (s *nativeDirService) applyDeletionGuard(ctx context.Context, m *domain.NativeDirMapping, plan *nativeDirPlan, rt *nativeDirRuntime) error {
	maxItems, maxPercent := s.cfg().DeletionGuardLimits()
	if plan.Deletions <= 0 {
		return nil
	}
	total := plan.Total
	percent := 100
	if total > 0 {
		percent = plan.Deletions * 100 / total
	}
	if plan.Deletions <= maxItems && percent <= maxPercent {
		return nil
	}
	reason := fmt.Sprintf("deletion guard: %d deletions (%d%%, %d local files) exceed limits (%d items / %d%%); mapping paused, no deletion applied",
		plan.Deletions, percent, total, maxItems, maxPercent)
	s.logger.Warn("native directory: deletion guard paused mapping", zap.Uint64("mappingId", m.ID), zap.String("reason", reason))
	return s.pauseByGuard(ctx, m, rt, reason)
}

func (s *nativeDirService) pauseByGuard(ctx context.Context, m *domain.NativeDirMapping, rt *nativeDirRuntime, reason string) error {
	m.Status = domain.NativeDirStatusPaused
	m.LastError = reason
	if err := s.repo.UpdateMapping(ctx, m); err != nil {
		s.logger.Warn("native directory: persist guard pause failed", zap.Uint64("mappingId", m.ID), zap.Error(err))
	}
	// Stop this runtime so no queued task can retry the deletion automatically.
	// 停止本运行时，避免排队任务自动重试删除。
	if rt != nil {
		rt.stop()
	}
	s.removeRuntime(m.ID)
	return &errNativeDirGuardPaused{Reason: reason}
}

type nativeDirMarker struct {
	MappingID uint64 `json:"mappingId"`
	UID       int64  `json:"uid"`
	VaultID   int64  `json:"vaultId"`
	CreatedAt string `json:"createdAt"`
}

func nativeDirMarkerPath(m *domain.NativeDirMapping) string {
	return filepath.Join(m.Path, nativeDirInternalDir, "marker.json")
}

func writeNativeDirMarker(m *domain.NativeDirMapping) error {
	if m == nil || strings.TrimSpace(m.Path) == "" {
		return nil
	}
	if err := os.MkdirAll(m.Path, 0o755); err != nil {
		return err
	}
	internalDir := filepath.Join(m.Path, nativeDirInternalDir)
	if err := os.MkdirAll(internalDir, 0o700); err != nil {
		return err
	}
	payload, err := json.MarshalIndent(&nativeDirMarker{
		MappingID: m.ID,
		UID:       m.UID,
		VaultID:   m.VaultID,
		CreatedAt: time.Now().UTC().Format(time.RFC3339),
	}, "", "  ")
	if err != nil {
		return err
	}
	return nativeDirWriteFileAtomic(nativeDirMarkerPath(m), payload, 0)
}

func (s *nativeDirService) verifyMountAndMarker(ctx context.Context, m *domain.NativeDirMapping, rt *nativeDirRuntime) error {
	if m == nil {
		return nil
	}
	info, err := os.Lstat(m.Path)
	if err != nil {
		return s.pauseByGuard(ctx, m, rt, fmt.Sprintf("mount guard: mapping directory %q is unavailable (%v); mapping paused", m.Path, err))
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return s.pauseByGuard(ctx, m, rt, fmt.Sprintf("mount guard: mapping path %q is not a directory; mapping paused", m.Path))
	}
	if !m.Initialized {
		return nil
	}
	markerPath := nativeDirMarkerPath(m)
	raw, err := os.ReadFile(markerPath)
	if err != nil {
		return s.pauseByGuard(ctx, m, rt, fmt.Sprintf("mount guard: missing or unreadable marker %q (%v); mapping paused to protect data", markerPath, err))
	}
	var marker nativeDirMarker
	if err := json.Unmarshal(raw, &marker); err != nil {
		return s.pauseByGuard(ctx, m, rt, fmt.Sprintf("mount guard: invalid marker %q (%v); mapping paused", markerPath, err))
	}
	if marker.MappingID != m.ID || marker.UID != m.UID || marker.VaultID != m.VaultID {
		return s.pauseByGuard(ctx, m, rt, fmt.Sprintf("mount guard: marker mismatch (got mapping=%d uid=%d vault=%d, want mapping=%d uid=%d vault=%d); mapping paused",
			marker.MappingID, marker.UID, marker.VaultID, m.ID, m.UID, m.VaultID))
	}
	return nil
}

// applyPlan applies every planned action. Failures are collected per path so one
// bad file cannot block the rest of the batch.
// applyPlan 应用全部计划动作。失败按路径收集，单个坏文件不会阻塞整批。
func (s *nativeDirService) applyPlan(ctx context.Context, m *domain.NativeDirMapping, rt *nativeDirRuntime, plan *nativeDirPlan) (int, []error) {
	ordered := append([]*nativeDirPlanAction{}, plan.Actions...)
	sort.SliceStable(ordered, func(i, j int) bool {
		pi, pj := nativeDirActionPriority(ordered[i].Action), nativeDirActionPriority(ordered[j].Action)
		if pi != pj {
			return pi < pj
		}
		if ordered[i].Action == nativeDirPlanRmdir {
			di, dj := strings.Count(ordered[i].Path, "/"), strings.Count(ordered[j].Path, "/")
			if di != dj {
				return di > dj
			}
			if len(ordered[i].Path) != len(ordered[j].Path) {
				return len(ordered[i].Path) > len(ordered[j].Path)
			}
			return ordered[i].Path > ordered[j].Path
		}
		return ordered[i].Path < ordered[j].Path
	})
	applied := 0
	var failures []error
	for _, a := range ordered {
		if rt != nil && rt.isStopped() {
			break
		}
		if err := s.applyAction(ctx, m, rt, plan, a); err != nil {
			failures = append(failures, fmt.Errorf("%s %s: %w", a.Action, a.Path, err))
			s.logger.Warn("native directory: action failed",
				zap.Uint64("mappingId", m.ID), zap.String("action", a.Action), zap.String("path", a.Path), zap.Error(err))
			continue
		}
		if a.Action != nativeDirPlanSync && a.Action != nativeDirPlanIgnore &&
			a.Action != nativeDirPlanConflict && a.Action != nativeDirPlanPrune &&
			a.Action != nativeDirPlanRenameSkipped {
			applied++
		}
	}
	return applied, failures
}

func nativeDirActionPriority(action string) int {
	switch action {
	case nativeDirPlanMkdir:
		return 0
	case nativeDirPlanRename:
		return 1
	case nativeDirPlanMaterialize:
		return 2
	case nativeDirPlanUpload:
		return 3
	case nativeDirPlanDeleteLocal:
		return 4
	case nativeDirPlanDeleteServer:
		return 5
	case nativeDirPlanRmdir:
		return 6
	case nativeDirPlanPrune:
		return 7
	default:
		return 8
	}
}

func (s *nativeDirService) applyAction(ctx context.Context, m *domain.NativeDirMapping, rt *nativeDirRuntime, plan *nativeDirPlan, a *nativeDirPlanAction) error {
	switch a.Action {
	case nativeDirPlanMkdir:
		return s.materializeFolder(ctx, m, rt, a)
	case nativeDirPlanRename:
		return s.renameResource(ctx, m, rt, a)
	case nativeDirPlanMaterialize:
		return s.materializeResource(ctx, m, rt, a)
	case nativeDirPlanUpload:
		return s.uploadResource(ctx, m, rt, a)
	case nativeDirPlanDeleteLocal:
		return s.deleteLocalFile(ctx, m, rt, a)
	case nativeDirPlanDeleteServer:
		return s.deleteServerResource(ctx, m, rt, a)
	case nativeDirPlanRmdir:
		abs, err := s.targetPath(m, a.Path)
		if err != nil {
			return err
		}
		if err := os.Remove(abs); err != nil && !os.IsNotExist(err) {
			// A non-empty directory simply stays; it is not an error worth surfacing.
			// 非空目录直接保留，不算错误。
			if !errors.Is(err, os.ErrExist) {
				if entries, readErr := os.ReadDir(abs); readErr == nil && len(entries) > 0 {
					return nil
				}
			}
		}
		return s.repo.DeleteItem(ctx, m.ID, a.Path)
	case nativeDirPlanConflict:
		if a.Item != nil && a.Item.State != domain.NativeDirItemStateConflict {
			a.Item.State = domain.NativeDirItemStateConflict
			if err := s.repo.UpsertItem(ctx, a.Item); err != nil {
				return err
			}
		}
		if !plan.Pending[a.Path] {
			if err := s.recordConflict(ctx, m, a.Path, a.Kind, firstNonEmpty(a.Reason, dto.SyncConflictReasonNoBaseline), a.Item, a.Server, a.Local); err != nil {
				return err
			}
			plan.Pending[a.Path] = true
		}
		return nil
	case nativeDirPlanSync:
		return s.markSynced(ctx, m, a)
	case nativeDirPlanPrune:
		return s.repo.DeleteItem(ctx, m.ID, a.Path)
	case nativeDirPlanIgnore, nativeDirPlanRenameSkipped:
		return nil
	}
	return nil
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

// markSynced records the agreed hash as the new baseline.
// markSynced 把双方一致的哈希记录为新基线。
func (s *nativeDirService) markSynced(ctx context.Context, m *domain.NativeDirMapping, a *nativeDirPlanAction) error {
	if a.Item == nil || a.Server == nil {
		return nil
	}
	item := a.Item
	item.Kind = a.Kind
	item.PathHash = a.Server.PathHash
	item.ResourceID = a.Server.ID
	item.BaseHash = a.Server.Hash
	item.ServerHash = a.Server.Hash
	item.ServerRevision = a.Server.Revision
	item.ServerMtime = a.Server.Mtime
	if a.Local != nil {
		item.LocalHash = a.Local.Hash
		item.LocalMtime = a.Local.Mtime
		item.LocalSize = a.Local.Size
	}
	item.State = domain.NativeDirItemStateSynced
	item.UpdatedAt = time.Now()
	return s.repo.UpsertItem(ctx, item)
}

// ---------------- materialize ----------------

func (s *nativeDirService) targetPath(m *domain.NativeDirMapping, rel string) (string, error) {
	clean := filepath.Clean(filepath.FromSlash(rel))
	if clean == "." || clean == ".." || filepath.IsAbs(clean) || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", code.ErrorNativeDirPathNotAllowed.WithDetails(rel)
	}
	abs := filepath.Join(m.Path, clean)
	if !pathWithin(m.Path, abs) {
		return "", code.ErrorNativeDirPathNotAllowed.WithDetails(rel)
	}
	return abs, nil
}

// ensureTargetParent creates the parent chain and refuses symlinked parents that
// escape the mapping root.
// ensureTargetParent 创建父级链，并拒绝逃逸出映射根的符号链接父目录。
func (s *nativeDirService) ensureTargetParent(m *domain.NativeDirMapping, abs string) error {
	parent := filepath.Dir(abs)
	if !pathWithin(m.Path, parent) {
		return code.ErrorNativeDirPathNotAllowed.WithDetails(parent)
	}
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return err
	}
	return ensureSymlinkedParentInside(m.Path, parent)
}

func (s *nativeDirService) materializeFolder(ctx context.Context, m *domain.NativeDirMapping, rt *nativeDirRuntime, a *nativeDirPlanAction) error {
	abs, err := s.targetPath(m, a.Path)
	if err != nil {
		return err
	}
	if err := s.ensureTargetParent(m, abs); err != nil {
		return err
	}
	if err := os.MkdirAll(abs, 0o755); err != nil {
		return err
	}
	s.suppressPaths(rt, a.Path)
	item := a.Item
	if item == nil {
		item = &domain.NativeDirItem{MappingID: m.ID, Path: a.Path, Kind: domain.NativeDirKindFolder}
	}
	item.Kind = domain.NativeDirKindFolder
	item.State = domain.NativeDirItemStateSynced
	if a.Server != nil {
		item.PathHash = a.Server.PathHash
		item.ResourceID = a.Server.ID
		item.ServerRevision = a.Server.Revision
		item.ServerMtime = a.Server.Mtime
	}
	item.UpdatedAt = time.Now()
	return s.repo.UpsertItem(ctx, item)
}

func (s *nativeDirService) materializeResource(ctx context.Context, m *domain.NativeDirMapping, rt *nativeDirRuntime, a *nativeDirPlanAction) error {
	if a.Server == nil {
		return nil
	}
	abs, err := s.targetPath(m, a.Path)
	if err != nil {
		return err
	}
	if err := s.ensureTargetParent(m, abs); err != nil {
		return err
	}

	var serverHash string
	pathHash := firstNonEmpty(a.Server.PathHash, util.EncodeHash32(a.Server.Path))
	switch a.Kind {
	case domain.NativeDirKindNote:
		note, err := s.noteSvc.Get(ctx, m.UID, &dto.NoteGetRequest{Vault: m.VaultName, Path: a.Server.Path, PathHash: pathHash})
		if err != nil {
			return err
		}
		data := []byte(note.Content)
		if err := nativeDirWriteFileAtomic(abs, data, note.Mtime); err != nil {
			return err
		}
		serverHash = note.ContentHash
		if serverHash == "" {
			serverHash = nativeDirHashBytes(data, domain.NativeDirKindNote)
		}
		localHash, hashErr := nativeDirHashFile(abs, domain.NativeDirKindNote)
		if hashErr != nil {
			return hashErr
		}
		if serverHash != "" && serverHash != localHash && util.HasNonBMPRune(note.Content) {
			canonical := util.EncodeHash32(note.Content)
			legacy := util.EncodeHash32Codepoint(note.Content)
			if legacy != canonical && serverHash == legacy && localHash == canonical {
				if realigner, ok := any(s.noteSvc).(noteLegacyHashRealigner); ok {
					aligned, rerr := realigner.RealignLegacyContentHash(ctx, m.UID, m.VaultName, a.Server.Path, pathHash, legacy, canonical)
					if rerr != nil {
						s.logger.Warn("native directory: realign legacy note hash during materialize failed",
							zap.Uint64("mappingId", m.ID), zap.String("path", a.Path), zap.Error(rerr))
					} else if aligned {
						serverHash = canonical
					}
				} else {
					serverHash = canonical
				}
			}
		}
		item := itemFor(a)
		if err := nativeDirPersistMaterialized(ctx, s, m, a, item, localHash, serverHash, note.Revision, note.ID, note.Mtime); err != nil {
			return err
		}
		a.Item = item
		s.suppressPaths(rt, a.Path)
		return nil
	case domain.NativeDirKindFile:
		rc, _, _, _, err := s.fileSvc.GetContent(ctx, m.UID, &dto.FileGetRequest{Vault: m.VaultName, Path: a.Server.Path, PathHash: pathHash})
		if err != nil {
			return err
		}
		defer rc.Close()
		if err := nativeDirWriteReaderAtomic(abs, rc, a.Server.Mtime); err != nil {
			return err
		}
		serverHash = a.Server.Hash
		localHash, hashErr := nativeDirHashFile(abs, domain.NativeDirKindFile)
		if hashErr != nil {
			return hashErr
		}
		item := itemFor(a)
		if err := nativeDirPersistMaterialized(ctx, s, m, a, item, localHash, serverHash, a.Server.Revision, a.Server.ID, a.Server.Mtime); err != nil {
			return err
		}
		a.Item = item
		s.suppressPaths(rt, a.Path)
		return nil
	case domain.NativeDirKindSetting:
		setting, err := s.settingSvc.Get(ctx, m.UID, &dto.SettingGetRequest{Vault: m.VaultName, Path: a.Server.Path, PathHash: pathHash})
		if errors.Is(err, code.ErrorSettingNotFound) && a.Server.PathHash != pathHash {
			// Legacy rows stored via /api/setting before PathHash backfill can have empty
			// PathHash; retry with the server row's literal PathHash when present.
			setting, err = s.settingSvc.Get(ctx, m.UID, &dto.SettingGetRequest{Vault: m.VaultName, PathHash: a.Server.PathHash})
		}
		if err != nil {
			return err
		}
		data, _, err := util.DecodeSettingContentBytes(setting.Content)
		if err != nil {
			return err
		}
		if err := nativeDirWriteFileAtomic(abs, data, setting.Mtime); err != nil {
			return err
		}
		serverHash = setting.ContentHash
		if serverHash == "" {
			serverHash = nativeDirHashBytes(data, domain.NativeDirKindSetting)
		}
		localHash, hashErr := nativeDirHashFile(abs, domain.NativeDirKindSetting)
		if hashErr != nil {
			return hashErr
		}
		item := itemFor(a)
		if err := nativeDirPersistMaterialized(ctx, s, m, a, item, localHash, serverHash, setting.Revision, setting.ID, setting.Mtime); err != nil {
			return err
		}
		a.Item = item
		s.suppressPaths(rt, a.Path)
		return nil
	}
	return nil
}

func itemFor(a *nativeDirPlanAction) *domain.NativeDirItem {
	if a.Item != nil {
		return a.Item
	}
	return &domain.NativeDirItem{Path: a.Path, Kind: a.Kind}
}

// nativeDirPersistMaterialized records the baseline of a file just written from
// the server. When the server changed between inventory and fetch, the base is
// left empty so the next cycle reports a conflict instead of silently choosing.
// nativeDirPersistMaterialized 记录刚由服务端写入文件的基线。若服务端在清单与读取
// 之间发生变化，基线留空，下一轮报冲突而不是静默选边。
func nativeDirPersistMaterialized(ctx context.Context, s *nativeDirService, m *domain.NativeDirMapping, a *nativeDirPlanAction, item *domain.NativeDirItem, localHash, serverHash, revision string, resourceID, serverMtime int64) error {
	item.MappingID = m.ID
	item.Kind = a.Kind
	item.Path = a.Path
	item.LocalHash = localHash
	item.ServerHash = serverHash
	item.ServerRevision = revision
	item.ResourceID = resourceID
	item.ServerMtime = serverMtime
	if a.Server != nil {
		item.PathHash = a.Server.PathHash
	}
	if localHash != "" && localHash == serverHash {
		item.BaseHash = serverHash
		item.State = domain.NativeDirItemStateSynced
	} else {
		item.BaseHash = ""
		item.State = domain.NativeDirItemStateConflict
	}
	item.UpdatedAt = time.Now()
	return s.repo.UpsertItem(ctx, item)
}

// ---------------- upload ----------------

func (s *nativeDirService) fetchServerEntry(ctx context.Context, m *domain.NativeDirMapping, path, kind string) (*nativeDirServerEntry, error) {
	pathHash := util.EncodeHash32(path)
	switch kind {
	case domain.NativeDirKindNote:
		_, note, _, err := s.noteSvc.UpdateCheckWithNote(ctx, m.UID, &dto.NoteUpdateCheckRequest{
			Vault:       m.VaultName,
			Path:        path,
			PathHash:    pathHash,
			ContentHash: "__native_dir_probe__",
		})
		if err != nil {
			return nil, err
		}
		if note == nil {
			return nil, nil
		}
		return &nativeDirServerEntry{
			Kind:      domain.NativeDirKindNote,
			Path:      path,
			PathHash:  note.PathHash,
			ID:        note.ID,
			Hash:      note.ContentHash,
			Revision:  note.Revision,
			Ctime:     note.Ctime,
			Mtime:     note.Mtime,
			Tombstone: note.Action == domain.NoteActionDelete,
		}, nil
	case domain.NativeDirKindFile:
		f, err := s.fileSvc.Get(ctx, m.UID, &dto.FileGetRequest{Vault: m.VaultName, Path: path, PathHash: pathHash})
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) || errors.Is(err, code.ErrorFileNotFound) {
				return nil, nil
			}
			return nil, err
		}
		if f == nil {
			return nil, nil
		}
		return &nativeDirServerEntry{
			Kind:      domain.NativeDirKindFile,
			Path:      path,
			PathHash:  f.PathHash,
			ID:        f.ID,
			Hash:      f.ContentHash,
			Revision:  f.Revision,
			Ctime:     f.Ctime,
			Mtime:     f.Mtime,
			Tombstone: f.Action == string(domain.FileActionDelete),
		}, nil
	case domain.NativeDirKindSetting:
		st, err := s.settingSvc.Get(ctx, m.UID, &dto.SettingGetRequest{Vault: m.VaultName, Path: path, PathHash: pathHash})
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) || errors.Is(err, code.ErrorSettingNotFound) {
				return nil, nil
			}
			return nil, err
		}
		if st == nil {
			return nil, nil
		}
		return &nativeDirServerEntry{
			Kind:      domain.NativeDirKindSetting,
			Path:      path,
			PathHash:  st.PathHash,
			ID:        st.ID,
			Hash:      st.ContentHash,
			Revision:  st.Revision,
			Ctime:     st.Ctime,
			Mtime:     st.Mtime,
			Tombstone: st.Action == string(domain.SettingActionDelete),
		}, nil
	case domain.NativeDirKindFolder:
		fd, err := s.folderSvc.Get(ctx, m.UID, &dto.FolderGetRequest{Vault: m.VaultName, Path: path, PathHash: pathHash})
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) || errors.Is(err, code.ErrorFolderNotFound) {
				return nil, nil
			}
			return nil, err
		}
		if fd == nil {
			return nil, nil
		}
		return &nativeDirServerEntry{
			Kind:      domain.NativeDirKindFolder,
			Path:      path,
			PathHash:  fd.PathHash,
			ID:        fd.ID,
			Revision:  fd.Revision,
			Ctime:     fd.Ctime,
			Mtime:     fd.Mtime,
			Tombstone: fd.Action == string(domain.FolderActionDelete),
		}, nil
	default:
		return nil, nil
	}
}

func (s *nativeDirService) prepareUploadBaseline(ctx context.Context, m *domain.NativeDirMapping, a *nativeDirPlanAction, kind, localHash string, localMtime int64, conflictResolved bool) (int64, int64, *dto.BaselineCommit, bool, error) {
	ctime := localMtime
	mtime := localMtime
	base := &dto.BaselineCommit{IsConflictResolved: conflictResolved}
	se, err := s.fetchServerEntry(ctx, m, a.Path, kind)
	if err != nil {
		return 0, 0, nil, false, err
	}
	if se != nil {
		if se.Ctime > 0 {
			ctime = se.Ctime
		}
		if se.Tombstone {
			if !conflictResolved {
				return 0, 0, nil, true, s.recordConflict(ctx, m, a.Path, a.Kind, dto.SyncConflictReasonRemoteDeleted, a.Item, se, a.Local)
			}
			if se.Hash == localHash {
				nowMs := time.Now().UnixMilli()
				if nowMs > mtime {
					mtime = nowMs
				}
			}
			if a.Item != nil {
				base.HasBase = a.Item.BaseHash != ""
				base.BaseHash = a.Item.BaseHash
			}
			base.BaseRevision = se.Revision
			return ctime, mtime, base, false, nil
		}
		if !conflictResolved {
			if a.Item == nil || a.Item.BaseHash == "" {
				return 0, 0, nil, true, s.recordConflict(ctx, m, a.Path, a.Kind, dto.SyncConflictReasonNoBaseline, a.Item, se, a.Local)
			}
			if se.Hash != a.Item.BaseHash {
				return 0, 0, nil, true, s.recordConflict(ctx, m, a.Path, a.Kind, dto.SyncConflictReasonBothModified, a.Item, se, a.Local)
			}
			base.HasBase = true
			base.BaseHash = a.Item.BaseHash
		} else if a.Item != nil && a.Item.BaseHash != "" {
			base.HasBase = true
			base.BaseHash = a.Item.BaseHash
		}
		base.BaseRevision = se.Revision
		return ctime, mtime, base, false, nil
	}
	if !conflictResolved && a.Item != nil && a.Item.BaseHash != "" {
		return 0, 0, nil, true, s.recordConflict(ctx, m, a.Path, a.Kind, dto.SyncConflictReasonServerMissing, a.Item, nil, a.Local)
	}
	return ctime, mtime, base, false, nil
}

func (s *nativeDirService) uploadResource(ctx context.Context, m *domain.NativeDirMapping, rt *nativeDirRuntime, a *nativeDirPlanAction) error {
	return s.uploadResourceWithOptions(ctx, m, rt, a, false)
}

func (s *nativeDirService) uploadResourceWithOptions(ctx context.Context, m *domain.NativeDirMapping, rt *nativeDirRuntime, a *nativeDirPlanAction, conflictResolved bool) error {
	if a.Local == nil {
		return nil
	}
	if a.Kind == domain.NativeDirKindFolder {
		return s.uploadFolder(ctx, m, rt, a, conflictResolved)
	}
	abs := a.Local.Abs
	if abs == "" {
		var err error
		abs, err = s.targetPath(m, a.Path)
		if err != nil {
			return err
		}
	}
	info, err := os.Lstat(abs)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return code.ErrorNativeDirPathNotAllowed.WithDetails(a.Path)
	}

	if a.Kind == domain.NativeDirKindFile {
		hash, err := nativeDirHashFile(abs, domain.NativeDirKindFile)
		if err != nil {
			return err
		}
		if a.Local.Hash != "" && hash != a.Local.Hash {
			return nil
		}
		a.Local.Size = info.Size()
		a.Local.Mtime = info.ModTime().UnixMilli()
		return s.uploadFile(ctx, m, rt, a, abs, hash, conflictResolved)
	}

	data, err := os.ReadFile(abs)
	if err != nil {
		return err
	}
	// Re-read the current state right before writing: the plan may be seconds old.
	// 写入前重新读取当前状态：计划可能已是数秒前的。
	hash := nativeDirHashBytes(data, a.Kind)
	if a.Local.Hash != "" && hash != a.Local.Hash {
		// The file changed after planning; leave it for the next cycle.
		// 计划后文件又变了，留给下一轮。
		return nil
	}
	a.Local.Size = info.Size()
	a.Local.Mtime = info.ModTime().UnixMilli()

	switch a.Kind {
	case domain.NativeDirKindNote:
		return s.uploadNote(ctx, m, rt, a, data, hash, conflictResolved)
	case domain.NativeDirKindSetting:
		return s.uploadSetting(ctx, m, rt, a, data, hash, conflictResolved)
	}
	return nil
}

func (s *nativeDirService) uploadNote(ctx context.Context, m *domain.NativeDirMapping, rt *nativeDirRuntime, a *nativeDirPlanAction, data []byte, hash string, conflictResolved bool) error {
	ctime, mtime, base, conflict, err := s.prepareUploadBaseline(ctx, m, a, domain.NativeDirKindNote, hash, a.Local.Mtime, conflictResolved)
	if conflict || err != nil {
		return err
	}

	req := &dto.NoteModifyOrCreateRequest{
		Vault:              m.VaultName,
		Path:               a.Path,
		PathHash:           util.EncodeHash32(a.Path),
		BaseHash:           base.BaseHash,
		BaseHashMissing:    !base.HasBase,
		BaseRevision:       base.BaseRevision,
		IsConflictResolved: base.IsConflictResolved,
		Content:            string(data),
		ContentHash:        hash,
		Ctime:              ctime,
		Mtime:              mtime,
		Baseline:           base,
	}
	_, note, err := s.noteSvc.ModifyOrCreate(ctx, m.UID, req, false)
	if err != nil {
		return s.conflictOrError(ctx, m, a, err)
	}
	if note == nil {
		return nil
	}
	s.suppressPaths(rt, a.Path)
	s.broadcast(m.UID, code.Success.WithData(note).WithVault(m.VaultName), "NoteSyncModify")
	return s.markUploaded(ctx, m, a, note.ContentHash, note.Revision, note.ID, note.PathHash, note.Mtime)
}

func (s *nativeDirService) uploadFile(ctx context.Context, m *domain.NativeDirMapping, rt *nativeDirRuntime, a *nativeDirPlanAction, abs, hash string, conflictResolved bool) error {
	ctime, mtime, base, conflict, err := s.prepareUploadBaseline(ctx, m, a, domain.NativeDirKindFile, hash, a.Local.Mtime, conflictResolved)
	if conflict || err != nil {
		return err
	}

	tmpDir := s.setTempPath(s.tempPath)
	if err := os.MkdirAll(tmpDir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(tmpDir, "native-dir-upload-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)
	src, err := os.Open(abs)
	if err != nil {
		tmp.Close()
		return err
	}
	_, copyErr := io.Copy(tmp, src)
	src.Close()
	closeErr := tmp.Close()
	if copyErr != nil {
		return copyErr
	}
	if closeErr != nil {
		return closeErr
	}
	copiedHash, err := util.EncodeHash32File(tmpPath)
	if err != nil {
		return err
	}
	if copiedHash != hash {
		return fmt.Errorf("temporary copy hash mismatch: %s != %s", copiedHash, hash)
	}

	req := &dto.FileUpdateRequest{
		Vault:              m.VaultName,
		Path:               a.Path,
		PathHash:           util.EncodeHash32(a.Path),
		ContentHash:        hash,
		SavePath:           tmpPath,
		Size:               a.Local.Size,
		Ctime:              ctime,
		Mtime:              mtime,
		BaseHash:           base.BaseHash,
		BaseHashMissing:    !base.HasBase,
		BaseRevision:       base.BaseRevision,
		IsConflictResolved: base.IsConflictResolved,
		Baseline:           base,
	}
	_, file, err := s.fileSvc.UpdateOrCreate(ctx, m.UID, req, false)
	if err != nil {
		return s.conflictOrError(ctx, m, a, err)
	}
	if file == nil {
		return nil
	}
	s.suppressPaths(rt, a.Path)
	s.broadcast(m.UID, code.Success.WithData(file.ToSyncModifyMessage()).WithVault(m.VaultName), "FileSyncUpdate")
	return s.markUploaded(ctx, m, a, file.ContentHash, file.Revision, file.ID, file.PathHash, file.Mtime)
}

func (s *nativeDirService) uploadSetting(ctx context.Context, m *domain.NativeDirMapping, rt *nativeDirRuntime, a *nativeDirPlanAction, data []byte, hash string, conflictResolved bool) error {
	ctime, mtime, base, conflict, err := s.prepareUploadBaseline(ctx, m, a, domain.NativeDirKindSetting, hash, a.Local.Mtime, conflictResolved)
	if conflict || err != nil {
		return err
	}

	req := &dto.SettingModifyOrCreateRequest{
		Vault:              m.VaultName,
		Path:               a.Path,
		PathHash:           util.EncodeHash32(a.Path),
		Content:            util.EncodeSettingContentBytes(data),
		ContentHash:        hash,
		Ctime:              ctime,
		Mtime:              mtime,
		BaseHash:           base.BaseHash,
		BaseHashMissing:    !base.HasBase,
		BaseRevision:       base.BaseRevision,
		IsConflictResolved: base.IsConflictResolved,
		Baseline:           base,
	}
	_, setting, err := s.settingSvc.ModifyOrCreate(ctx, m.UID, req, false)
	if err != nil {
		return s.conflictOrError(ctx, m, a, err)
	}
	if setting == nil {
		return nil
	}
	s.suppressPaths(rt, a.Path)
	s.broadcast(m.UID, code.Success.WithData(dto.SettingSyncModifyMessage{
		Vault:            m.VaultName,
		Path:             setting.Path,
		PathHash:         setting.PathHash,
		Content:          setting.Content,
		ContentHash:      setting.ContentHash,
		Ctime:            setting.Ctime,
		Mtime:            setting.Mtime,
		UpdatedTimestamp: setting.UpdatedTimestamp,
		Revision:         setting.Revision,
	}).WithVault(m.VaultName), "SettingSyncModify")
	return s.markUploaded(ctx, m, a, setting.ContentHash, setting.Revision, setting.ID, setting.PathHash, setting.Mtime)
}

func (s *nativeDirService) uploadFolder(ctx context.Context, m *domain.NativeDirMapping, rt *nativeDirRuntime, a *nativeDirPlanAction, conflictResolved bool) error {
	se, err := s.fetchServerEntry(ctx, m, a.Path, domain.NativeDirKindFolder)
	if err != nil {
		return err
	}
	if se != nil && !se.Tombstone {
		return s.markUploaded(ctx, m, a, "", se.Revision, se.ID, se.PathHash, se.Mtime)
	}
	if se != nil && se.Tombstone && !conflictResolved {
		return s.recordConflict(ctx, m, a.Path, a.Kind, dto.SyncConflictReasonRemoteDeleted, a.Item, se, a.Local)
	}
	if se == nil && !conflictResolved && a.Item != nil && a.Item.ServerRevision != "" {
		return s.recordConflict(ctx, m, a.Path, a.Kind, dto.SyncConflictReasonServerMissing, a.Item, nil, a.Local)
	}
	var rev string
	if se != nil {
		rev = se.Revision
	}
	var base *dto.BaselineCommit
	if conflictResolved || rev != "" {
		base = &dto.BaselineCommit{
			BaseRevision:       rev,
			IsConflictResolved: conflictResolved,
		}
	}
	req := &dto.FolderCreateRequest{
		Vault:              m.VaultName,
		Path:               a.Path,
		PathHash:           util.EncodeHash32(a.Path),
		BaseRevision:       rev,
		IsConflictResolved: conflictResolved,
		Baseline:           base,
	}
	folder, err := s.folderSvc.UpdateOrCreate(ctx, m.UID, req)
	if err != nil {
		return s.conflictOrError(ctx, m, a, err)
	}
	s.suppressPaths(rt, a.Path)
	s.broadcast(m.UID, code.Success.WithData(dto.FolderSyncModifyMessage{
		Path:             folder.Path,
		PathHash:         folder.PathHash,
		Ctime:            folder.Ctime,
		Mtime:            folder.Mtime,
		UpdatedTimestamp: folder.UpdatedTimestamp,
		Revision:         folder.Revision,
	}).WithVault(m.VaultName), "FolderSyncModify")
	return s.markUploaded(ctx, m, a, "", folder.Revision, folder.ID, folder.PathHash, folder.Mtime)
}

func (s *nativeDirService) markUploaded(ctx context.Context, m *domain.NativeDirMapping, a *nativeDirPlanAction, hash, revision string, resourceID int64, pathHash string, serverMtime int64) error {
	item := itemFor(a)
	item.MappingID = m.ID
	item.Path = a.Path
	item.Kind = a.Kind
	if a.Local != nil && !a.Local.IsDir {
		item.LocalHash = a.Local.Hash
		item.LocalMtime = a.Local.Mtime
		item.LocalSize = a.Local.Size
	}
	item.ServerHash = hash
	item.ServerRevision = revision
	item.ResourceID = resourceID
	item.PathHash = pathHash
	item.ServerMtime = serverMtime
	item.BaseHash = hash
	item.State = domain.NativeDirItemStateSynced
	item.UpdatedAt = time.Now()
	a.Item = item
	return s.repo.UpsertItem(ctx, item)
}

// conflictOrError turns a baseline rejection into a recorded conflict and passes
// every other error through.
// conflictOrError 把基线拒绝转成冲突记录，其余错误原样返回。
func (s *nativeDirService) conflictOrError(ctx context.Context, m *domain.NativeDirMapping, a *nativeDirPlanAction, err error) error {
	var conflict *dto.BaselineConflictError
	if errors.As(err, &conflict) {
		se := &nativeDirServerEntry{Hash: conflict.ServerHash, Revision: conflict.ServerRevision}
		return s.recordConflict(ctx, m, a.Path, a.Kind, conflict.Reason, a.Item, se, a.Local)
	}
	return err
}

// ---------------- deletes ----------------

func (s *nativeDirService) deleteLocalFile(ctx context.Context, m *domain.NativeDirMapping, rt *nativeDirRuntime, a *nativeDirPlanAction) error {
	abs, err := s.targetPath(m, a.Path)
	if err != nil {
		return err
	}
	info, err := os.Lstat(abs)
	if os.IsNotExist(err) {
		return s.repo.DeleteItem(ctx, m.ID, a.Path)
	}
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return s.recordConflict(ctx, m, a.Path, a.Kind, dto.SyncConflictReasonBothModified, a.Item, a.Server, a.Local)
	}
	// Re-read: never delete a file that changed after the plan was computed.
	// 重新读取：绝不删除计划生成后又发生变化的文件。
	if currentHash, err := nativeDirHashFile(abs, a.Kind); err != nil || (a.Local != nil && currentHash != a.Local.Hash) {
		return s.recordConflict(ctx, m, a.Path, a.Kind, dto.SyncConflictReasonBothModified, a.Item, a.Server, a.Local)
	}
	if err := nativeDirMoveToTrash(m, abs, a.Path, a.Item); err != nil {
		return err
	}
	s.suppressPaths(rt, a.Path)
	return s.repo.DeleteItem(ctx, m.ID, a.Path)
}

// nativeDirMoveToTrash moves a deleted file into the bookkeeping trash directory
// inside the mapping instead of unlinking it, so an administrator can restore it.
// nativeDirMoveToTrash 把被删除文件移入映射内的簿记回收目录而不是直接抹掉，
// 管理员可以恢复。
func nativeDirMoveToTrash(m *domain.NativeDirMapping, abs, rel string, item *domain.NativeDirItem) error {
	stamp := time.Now().UTC().Format("20060102T150405.000")
	dir := filepath.Join(m.Path, nativeDirInternalDir, "trash", fmt.Sprint(m.ID), stamp, filepath.Dir(filepath.FromSlash(rel)))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	target := filepath.Join(dir, filepath.Base(filepath.FromSlash(rel)))
	if item != nil && item.ServerRevision != "" {
		target += ".rev-" + item.ServerRevision
	}
	if _, err := os.Lstat(target); err == nil {
		target += "." + fmt.Sprint(time.Now().UnixNano())
	}
	return os.Rename(abs, target)
}

func (s *nativeDirService) deleteServerResource(ctx context.Context, m *domain.NativeDirMapping, rt *nativeDirRuntime, a *nativeDirPlanAction) error {
	if a.Server == nil {
		return nil
	}
	base := &dto.BaselineCommit{}
	if a.Item != nil {
		base.HasBase = a.Item.BaseHash != ""
		base.BaseHash = a.Item.BaseHash
		base.BaseRevision = a.Server.Revision
	}
	pathHash := a.Server.PathHash
	if pathHash == "" {
		pathHash = util.EncodeHash32(a.Path)
	}
	switch a.Kind {
	case domain.NativeDirKindNote:
		note, err := s.noteSvc.Delete(ctx, m.UID, &dto.NoteDeleteRequest{
			Vault: m.VaultName, Path: a.Path, PathHash: pathHash,
			BaseHash: base.BaseHash, BaseHashMissing: !base.HasBase, BaseRevision: base.BaseRevision,
			Baseline: base,
		})
		if err != nil {
			return s.conflictOrError(ctx, m, a, err)
		}
		if note != nil && !note.Unchanged {
			s.broadcast(m.UID, code.Success.WithData(note).WithVault(m.VaultName), "NoteSyncDelete")
		}
	case domain.NativeDirKindFile:
		file, err := s.fileSvc.Delete(ctx, m.UID, &dto.FileDeleteRequest{
			Vault: m.VaultName, Path: a.Path, PathHash: pathHash,
			BaseHash: base.BaseHash, BaseHashMissing: !base.HasBase, BaseRevision: base.BaseRevision,
			Baseline: base,
		})
		if err != nil {
			return s.conflictOrError(ctx, m, a, err)
		}
		if file != nil && !file.Unchanged {
			s.broadcast(m.UID, code.Success.WithData(dto.FileSyncDeleteMessage{
				Path:             file.Path,
				PathHash:         file.PathHash,
				Ctime:            file.Ctime,
				Mtime:            file.Mtime,
				Size:             file.Size,
				UpdatedTimestamp: file.UpdatedTimestamp,
				Revision:         file.Revision,
				ContentHash:      file.ContentHash,
			}).WithVault(m.VaultName), "FileSyncDelete")
		}
	case domain.NativeDirKindSetting:
		setting, err := s.settingSvc.Delete(ctx, m.UID, &dto.SettingDeleteRequest{
			Vault: m.VaultName, Path: a.Path, PathHash: pathHash,
			BaseHash: base.BaseHash, BaseHashMissing: !base.HasBase, BaseRevision: base.BaseRevision,
			Baseline: base,
		})
		if err != nil {
			return s.conflictOrError(ctx, m, a, err)
		}
		if setting != nil && !setting.Unchanged {
			s.broadcast(m.UID, code.Success.WithData(dto.SettingSyncDeleteMessage{
				Path: setting.Path, PathHash: setting.PathHash,
				Ctime: setting.Ctime, Mtime: setting.Mtime, UpdatedTimestamp: setting.UpdatedTimestamp,
				Revision: setting.Revision, ContentHash: setting.ContentHash,
			}).WithVault(m.VaultName), "SettingSyncDelete")
		}
	case domain.NativeDirKindFolder:
		folder, err := s.folderSvc.Delete(ctx, m.UID, &dto.FolderDeleteRequest{
			Vault: m.VaultName, Path: a.Path, PathHash: pathHash,
			BaseRevision: base.BaseRevision, Baseline: base,
		})
		if err != nil {
			return s.conflictOrError(ctx, m, a, err)
		}
		if folder != nil && !folder.Unchanged {
			s.broadcast(m.UID, code.Success.WithData(dto.FolderSyncDeleteMessage{
				Path: folder.Path, PathHash: folder.PathHash,
				Ctime: folder.Ctime, Mtime: folder.Mtime, UpdatedTimestamp: folder.UpdatedTimestamp,
			}).WithVault(m.VaultName), "FolderSyncDelete")
		}
	}
	return s.repo.DeleteItem(ctx, m.ID, a.Path)
}

// ---------------- rename ----------------

// detectRenameActions folds an unambiguous local rename (one deleted server path
// and one new local path with the same content hash) into a single rename action,
// so history and links survive instead of being lost to delete+create.
// detectRenameActions 把无歧义的本地重命名（服务端旧路径被本地删除、新本地路径内容
// 哈希相同）折叠为一个重命名动作，保住历史与链接，而不是删掉再新建。
func detectRenameActions(plan *nativeDirPlan) {
	deletes := map[string][]*nativeDirPlanAction{}
	uploads := map[string][]*nativeDirPlanAction{}
	for _, a := range plan.Actions {
		if a.Kind != domain.NativeDirKindNote && a.Kind != domain.NativeDirKindFile {
			continue
		}
		// The two halves of a rename are planned from different sides: the
		// disappearing server row has only Server+Item, the appearing local file
		// has only Local. They are paired by content hash below.
		// 重命名的两半来自不同侧：消失的服务端行只有 Server+Item，新出现的
		// 本地文件只有 Local；下面按内容哈希配对。
		switch a.Action {
		case nativeDirPlanDeleteServer:
			if a.Server == nil || a.Server.Hash == "" || a.Reason != "local_deleted" {
				continue
			}
			if a.Item != nil && a.Item.BaseHash == a.Server.Hash {
				key := a.Kind + ":" + a.Server.Hash
				deletes[key] = append(deletes[key], a)
			}
		case nativeDirPlanUpload:
			if a.Local == nil || a.Local.IsDir || a.Local.Hash == "" || a.Item != nil {
				continue
			}
			key := a.Kind + ":" + a.Local.Hash
			uploads[key] = append(uploads[key], a)
		}
	}
	renames := 0
	for key, dels := range deletes {
		ups := uploads[key]
		if len(dels) != 1 || len(ups) != 1 {
			continue
		}
		d, u := dels[0], ups[0]
		d.Action = nativeDirPlanRenameSkipped
		u.Action = nativeDirPlanRenameSkipped
		rename := &nativeDirPlanAction{
			Action:     nativeDirPlanRename,
			Path:       u.Path,
			Kind:       d.Kind,
			Reason:     "local_rename",
			Server:     d.Server,
			Local:      u.Local,
			Item:       d.Item,
			RenameFrom: d.Path,
		}
		plan.Actions = append(plan.Actions, rename)
		renames++
	}
	if renames > 0 && plan.Deletions >= renames {
		plan.Deletions -= renames
	}
}

func (s *nativeDirService) renameResource(ctx context.Context, m *domain.NativeDirMapping, rt *nativeDirRuntime, a *nativeDirPlanAction) error {
	if a.Server == nil || a.Local == nil || a.RenameFrom == "" {
		return nil
	}
	oldPath := a.RenameFrom
	oldHash := a.Server.PathHash
	if oldHash == "" {
		oldHash = util.EncodeHash32(oldPath)
	}
	newHash := util.EncodeHash32(a.Path)

	var serverRev string
	var resourceID int64
	var serverMtime int64
	var serverPathHash string

	switch a.Kind {
	case domain.NativeDirKindNote:
		oldNote, newNote, err := s.noteSvc.Rename(ctx, m.UID, &dto.NoteRenameRequest{
			Vault: m.VaultName, Path: a.Path, PathHash: newHash,
			OldPath: oldPath, OldPathHash: oldHash,
		})
		if err != nil {
			return s.recordConflict(ctx, m, a.Path, a.Kind, dto.SyncConflictReasonBothModified, a.Item, a.Server, a.Local)
		}
		if newNote != nil {
			serverRev = newNote.Revision
			resourceID = newNote.ID
			serverMtime = newNote.Mtime
			serverPathHash = newNote.PathHash
			s.suppressPaths(rt, oldPath, a.Path)
			s.broadcast(m.UID, code.Success.WithData(dto.NoteSyncRenameMessage{
				Path: newNote.Path, PathHash: newNote.PathHash, ContentHash: newNote.ContentHash,
				Ctime: newNote.Ctime, Mtime: newNote.Mtime, Size: newNote.Size,
				OldPath: oldPath, OldPathHash: oldHash, UpdatedTimestamp: newNote.UpdatedTimestamp,
			}).WithVault(m.VaultName), "NoteSyncRename")
		}
		_ = oldNote
	case domain.NativeDirKindFile:
		oldFile, newFile, err := s.fileSvc.Rename(ctx, m.UID, &dto.FileRenameRequest{
			Vault: m.VaultName, Path: a.Path, PathHash: newHash,
			OldPath: oldPath, OldPathHash: oldHash,
		})
		if err != nil {
			return s.recordConflict(ctx, m, a.Path, a.Kind, dto.SyncConflictReasonBothModified, a.Item, a.Server, a.Local)
		}
		if newFile != nil {
			serverRev = newFile.Revision
			resourceID = newFile.ID
			serverMtime = newFile.Mtime
			serverPathHash = newFile.PathHash
			s.suppressPaths(rt, oldPath, a.Path)
			s.broadcast(m.UID, code.Success.WithData(dto.FileSyncRenameMessage{
				Path: newFile.Path, PathHash: newFile.PathHash, ContentHash: newFile.ContentHash,
				Ctime: newFile.Ctime, Mtime: newFile.Mtime, Size: newFile.Size,
				OldPath: oldPath, OldPathHash: oldHash, UpdatedTimestamp: newFile.UpdatedTimestamp,
			}).WithVault(m.VaultName), "FileSyncRename")
		}
		_ = oldFile
	default:
		return nil
	}

	if err := s.repo.DeleteItem(ctx, m.ID, oldPath); err != nil {
		return err
	}
	item := itemFor(a)
	item.MappingID = m.ID
	item.Path = a.Path
	item.Kind = a.Kind
	item.PathHash = firstNonEmpty(serverPathHash, newHash)
	item.LocalHash = a.Local.Hash
	item.LocalMtime = a.Local.Mtime
	item.LocalSize = a.Local.Size
	item.ServerHash = a.Local.Hash
	item.ServerRevision = serverRev
	item.ResourceID = resourceID
	item.ServerMtime = serverMtime
	item.BaseHash = a.Local.Hash
	item.State = domain.NativeDirItemStateSynced
	item.UpdatedAt = time.Now()
	return s.repo.UpsertItem(ctx, item)
}

// ---------------- conflict resolution ----------------

// applyConflictResolution applies an administrator's explicit choice. It always
// re-reads both sides; a choice made against a stale conflict cannot silently
// overwrite newer content.
// applyConflictResolution 执行管理员的明确选择；总是重新读取双方，基于过期冲突的
// 选择不会静默覆盖更新的内容。
func (s *nativeDirService) applyConflictResolution(ctx context.Context, m *domain.NativeDirMapping, c *domain.NativeDirConflict, action string) (*domain.NativeDirConflict, error) {
	if c.State == domain.NativeDirConflictStateResolved {
		return nil, code.ErrorNativeDirConflictNotFound.WithDetails("conflict is already resolved")
	}
	item, _ := s.repo.GetItem(ctx, m.ID, c.Path)
	if item == nil {
		item = &domain.NativeDirItem{MappingID: m.ID, Path: c.Path, Kind: c.Kind}
	}
	abs, err := s.targetPath(m, c.Path)
	if err != nil {
		return nil, err
	}
	rt := s.getRuntime(m.ID)
	if rt != nil {
		rt.reconcileMu.Lock()
		defer rt.reconcileMu.Unlock()
	}

	if action == domain.NativeDirConflictActionSkip {
		c.State = domain.NativeDirConflictStateSkipped
		c.Resolution = action
		c.UpdatedAt = time.Now()
		if err := s.repo.UpdateConflict(ctx, c); err != nil {
			return nil, err
		}
		item.State = domain.NativeDirItemStateConflict
		_ = s.repo.UpsertItem(ctx, item)
		return c, nil
	}

	se, err := s.fetchServerEntry(ctx, m, c.Path, c.Kind)
	if err != nil {
		return nil, err
	}
	if conflictServerDrifted(c, se) {
		if se != nil {
			c.ServerHash = se.Hash
			c.ServerRevision = se.Revision
		} else {
			c.ServerHash = ""
			c.ServerRevision = ""
		}
		c.UpdatedAt = time.Now()
		_ = s.repo.UpdateConflict(ctx, c)
		return nil, code.ErrorSyncConflict.WithDetails("server state changed since conflict was recorded; refresh conflicts and retry")
	}

	if c.Kind != domain.NativeDirKindFolder && c.LocalHash != "" {
		if info, statErr := os.Lstat(abs); statErr == nil && info.Mode()&os.ModeSymlink == 0 && info.Mode().IsRegular() {
			if curHash, hashErr := nativeDirHashFile(abs, c.Kind); hashErr == nil && curHash != c.LocalHash {
				c.LocalHash = curHash
				c.UpdatedAt = time.Now()
				_ = s.repo.UpdateConflict(ctx, c)
				return nil, code.ErrorSyncConflict.WithDetails("local file changed since conflict was recorded; refresh conflicts and retry")
			}
		}
	}

	switch action {
	case domain.NativeDirConflictActionKeepServer:
		if se == nil || se.Tombstone {
			if info, statErr := os.Lstat(abs); statErr == nil {
				if info.Mode()&os.ModeSymlink != 0 {
					return nil, code.ErrorNativeDirPathNotAllowed.WithDetails("refusing symlink")
				}
				if info.IsDir() {
					if remErr := os.Remove(abs); remErr != nil {
						return nil, remErr
					}
				} else if info.Mode().IsRegular() {
					if trashErr := nativeDirMoveToTrash(m, abs, c.Path, item); trashErr != nil {
						return nil, trashErr
					}
					s.suppressPaths(rt, c.Path)
				}
			}
			_ = s.repo.DeleteItem(ctx, m.ID, c.Path)
			item = nil
		} else if c.Kind == domain.NativeDirKindFolder {
			if info, statErr := os.Lstat(abs); statErr == nil && !info.IsDir() {
				if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
					return nil, code.ErrorNativeDirPathNotAllowed.WithDetails("refusing non-regular local path")
				}
				if trashErr := nativeDirMoveToTrash(m, abs, c.Path, item); trashErr != nil {
					return nil, trashErr
				}
			}
			a := &nativeDirPlanAction{Action: nativeDirPlanMkdir, Path: c.Path, Kind: c.Kind, Item: item, Server: se}
			if err := s.materializeFolder(ctx, m, rt, a); err != nil {
				return nil, err
			}
		} else {
			if info, statErr := os.Lstat(abs); statErr == nil && info.IsDir() {
				if remErr := os.Remove(abs); remErr != nil {
					return nil, remErr
				}
			}
			a := &nativeDirPlanAction{Action: nativeDirPlanMaterialize, Path: c.Path, Kind: c.Kind, Item: item, Server: se}
			if err := s.materializeResource(ctx, m, rt, a); err != nil {
				return nil, err
			}
			item = a.Item
		}
	case domain.NativeDirConflictActionKeepLocal:
		info, statErr := os.Lstat(abs)
		if statErr != nil {
			return nil, code.ErrorNativeDirConflictNotFound.WithDetails("local file is missing")
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return nil, code.ErrorNativeDirPathNotAllowed.WithDetails("refusing symlink")
		}
		if (c.Kind == domain.NativeDirKindFolder && !info.IsDir()) || (c.Kind != domain.NativeDirKindFolder && info.IsDir()) {
			return nil, code.ErrorNativeDirActionInvalid.WithDetails("cannot keep_local when local entry type differs from server resource kind")
		}
		if c.Kind == domain.NativeDirKindFolder {
			a := &nativeDirPlanAction{
				Action: nativeDirPlanUpload,
				Path:   c.Path,
				Kind:   c.Kind,
				Item:   item,
				Local:  &nativeDirLocalEntry{Path: c.Path, Abs: abs, IsDir: true, Mtime: info.ModTime().UnixMilli()},
			}
			if err := s.uploadFolder(ctx, m, rt, a, true); err != nil {
				return nil, err
			}
		} else {
			hash, err := nativeDirHashFile(abs, c.Kind)
			if err != nil {
				return nil, err
			}
			le := &nativeDirLocalEntry{Path: c.Path, Abs: abs, Hash: hash, Size: info.Size(), Mtime: info.ModTime().UnixMilli()}
			a := &nativeDirPlanAction{Action: nativeDirPlanUpload, Path: c.Path, Kind: c.Kind, Item: item, Local: le}
			if err := s.uploadResourceWithOptions(ctx, m, rt, a, true); err != nil {
				return nil, err
			}
		}
		if reloaded, err := s.repo.GetItem(ctx, m.ID, c.Path); err == nil && reloaded != nil {
			item = reloaded
		}
	case domain.NativeDirConflictActionKeepBoth:
		info, statErr := os.Lstat(abs)
		if statErr != nil {
			return nil, code.ErrorNativeDirConflictNotFound.WithDetails("local file is missing")
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return nil, code.ErrorNativeDirPathNotAllowed.WithDetails("refusing symlink")
		}
		ext := filepath.Ext(c.Path)
		stem := strings.TrimSuffix(c.Path, ext)
		localName := fmt.Sprintf("%s.fns-local-%s%s", stem, time.Now().UTC().Format("20060102T150405"), ext)
		bothPath, err := s.targetPath(m, localName)
		if err != nil {
			return nil, err
		}
		if _, existsErr := os.Lstat(bothPath); existsErr == nil {
			localName = fmt.Sprintf("%s.fns-local-%s-%d%s", stem, time.Now().UTC().Format("20060102T150405"), time.Now().UTC().Nanosecond(), ext)
			bothPath, err = s.targetPath(m, localName)
			if err != nil {
				return nil, err
			}
		}
		if err := s.ensureTargetParent(m, bothPath); err != nil {
			return nil, err
		}
		if err := os.Rename(abs, bothPath); err != nil {
			return nil, err
		}
		c.LocalPath = localName
		if rt != nil {
			s.suppressPaths(rt, localName, c.Path)
		}
		if se != nil && !se.Tombstone {
			a := &nativeDirPlanAction{Action: nativeDirPlanMaterialize, Path: c.Path, Kind: c.Kind, Item: item, Server: se}
			if c.Kind == domain.NativeDirKindFolder {
				if err := s.materializeFolder(ctx, m, rt, a); err != nil {
					return nil, err
				}
			} else {
				if err := s.materializeResource(ctx, m, rt, a); err != nil {
					return nil, err
				}
			}
			item = a.Item
		} else {
			_ = s.repo.DeleteItem(ctx, m.ID, c.Path)
			item = nil
		}
	}

	c.State = domain.NativeDirConflictStateResolved
	c.Resolution = action
	c.LocalHash = ""
	c.ServerHash = ""
	c.UpdatedAt = time.Now()
	if err := s.repo.UpdateConflict(ctx, c); err != nil {
		return nil, err
	}
	if item != nil && item.State == domain.NativeDirItemStateConflict {
		item.State = domain.NativeDirItemStateSynced
		_ = s.repo.UpsertItem(ctx, item)
	}
	return c, nil
}

func conflictServerDrifted(c *domain.NativeDirConflict, se *nativeDirServerEntry) bool {
	if c == nil {
		return false
	}
	if c.ServerRevision != "" {
		return se == nil || se.Revision != c.ServerRevision
	}
	return se != nil && !se.Tombstone
}

// ---------------- helpers ----------------

func (s *nativeDirService) suppressPaths(rt *nativeDirRuntime, rels ...string) {
	if rt == nil {
		return
	}
	d := s.cfg().Debounce()
	if d <= 0 {
		d = 2 * time.Second
	}
	for _, rel := range rels {
		if rel == "" {
			continue
		}
		rt.suppress(rel, d*3)
	}
}

// nativeDirWriteFileAtomic writes through a temp file in the target directory,
// fsyncs, then renames over the destination. The temp file never lives on another
// filesystem, and an existing symlink is refused rather than followed.
// nativeDirWriteFileAtomic 在目标目录内写临时文件、fsync 后重命名覆盖目标。临时文件
// 绝不跨文件系统，目标若是符号链接则拒绝而不是跟随。
func nativeDirWriteFileAtomic(abs string, data []byte, mtimeMs int64) error {
	dir := filepath.Dir(abs)
	if info, err := os.Lstat(abs); err == nil {
		if info.Mode()&os.ModeSymlink != 0 || info.IsDir() {
			return fmt.Errorf("refusing to overwrite non-regular target %q", abs)
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(abs)+".fns-tmp-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmpPath, 0o644); err != nil {
		return err
	}
	if mtimeMs > 0 {
		_ = os.Chtimes(tmpPath, time.Now(), time.UnixMilli(mtimeMs))
	}
	if err := os.Rename(tmpPath, abs); err != nil {
		return err
	}
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	return nil
}

// nativeDirWriteReaderAtomic streams reader into the same atomic temp+rename
// protocol used for files.
// nativeDirWriteReaderAtomic 用与文件相同的临时文件+重命名协议写入 reader。
func nativeDirWriteReaderAtomic(abs string, reader io.Reader, mtimeMs int64) error {
	dir := filepath.Dir(abs)
	if info, err := os.Lstat(abs); err == nil {
		if info.Mode()&os.ModeSymlink != 0 || info.IsDir() {
			return fmt.Errorf("refusing to overwrite non-regular target %q", abs)
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(abs)+".fns-tmp-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)
	if _, err := io.Copy(tmp, reader); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmpPath, 0o644); err != nil {
		return err
	}
	if mtimeMs > 0 {
		_ = os.Chtimes(tmpPath, time.Now(), time.UnixMilli(mtimeMs))
	}
	if err := os.Rename(tmpPath, abs); err != nil {
		return err
	}
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	return nil
}
