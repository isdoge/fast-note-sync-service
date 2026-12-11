package service

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/haierkeys/fast-note-sync-service/internal/domain"
	"github.com/haierkeys/fast-note-sync-service/internal/dto"
	"github.com/haierkeys/fast-note-sync-service/pkg/util"
	"go.uber.org/zap"
)

// nativeDirInternalDir is the bookkeeping directory created inside a mapping
// target. It holds temporary files and preserved copies of overwritten or
// deleted files; the walker always skips it.
// nativeDirInternalDir 是映射目标内的簿记目录，保存临时文件以及被覆盖或删除
// 文件的保留副本；扫描始终跳过它。
const nativeDirInternalDir = ".fns-native-dir"

// Plan action names.
// 计划动作名称。
const (
	nativeDirPlanSync         = "sync"
	nativeDirPlanMaterialize  = "materialize"
	nativeDirPlanUpload       = "upload"
	nativeDirPlanDeleteLocal  = "delete_local"
	nativeDirPlanDeleteServer = "delete_server"
	nativeDirPlanConflict     = "conflict"
	nativeDirPlanIgnore       = "ignore"
	nativeDirPlanMkdir        = "mkdir"
	nativeDirPlanRmdir        = "rmdir"
	nativeDirPlanPrune        = "prune"
	nativeDirPlanRename       = "rename"
)

// nativeDirServerEntry is one server-side inventory row.
// nativeDirServerEntry 是一条服务端清单记录。
type nativeDirServerEntry struct {
	Kind      string
	Path      string
	PathHash  string
	ID        int64
	Hash      string
	Revision  string
	Ctime     int64
	Mtime     int64
	Tombstone bool
}

// nativeDirLocalEntry is one directory-side inventory row.
// nativeDirLocalEntry 是一条目录侧清单记录。
type nativeDirLocalEntry struct {
	Path  string
	Abs   string
	IsDir bool
	Hash  string
	Size  int64
	Mtime int64
}

// nativeDirPlanAction is one decided change.
// nativeDirPlanAction 是一条已决定的变更。
type nativeDirPlanAction struct {
	Action string
	Path   string
	Kind   string
	Reason string
	Server *nativeDirServerEntry
	Local  *nativeDirLocalEntry
	Item   *domain.NativeDirItem
	// RenameFrom is set only on a rename action: the server path being moved.
	// RenameFrom 仅在重命名动作上设置：被移动的服务端路径。
	RenameFrom string
}

type nativeDirPlan struct {
	Actions   []*nativeDirPlanAction
	Deletions int
	Total     int // local file count, for the percentage guard // 本地文件数，用于百分比保护
	Pending   map[string]bool
}

// ---------------- inventory ----------------

func cleanServerPath(raw string) (string, bool) {
	cleaned, ok := util.CleanVaultPath(raw)
	if !ok {
		return "", false
	}
	return filepath.ToSlash(cleaned), true
}

// collectServerInventory builds the authoritative server-side inventory from
// the existing service layer (never by reading internal files directly).
// collectServerInventory 通过既有服务层构建权威的服务端清单，绝不直接读取内部文件。
func (s *nativeDirService) collectServerInventory(ctx context.Context, m *domain.NativeDirMapping) (map[string]*nativeDirServerEntry, error) {
	out := make(map[string]*nativeDirServerEntry)

	put := func(e *nativeDirServerEntry) {
		if e == nil {
			return
		}
		existing, ok := out[e.Path]
		if ok && !existing.Tombstone && e.Tombstone {
			return
		}
		out[e.Path] = e
	}

	if m.IncludeNotes {
		notes, err := s.noteSvc.ListByLastTime(ctx, m.UID, &dto.NoteSyncRequest{Vault: m.VaultName, LastTime: 0})
		if err != nil {
			return nil, err
		}
		for _, n := range notes {
			p, ok := cleanServerPath(n.Path)
			if !ok {
				s.logger.Warn("native directory: skip invalid note path", zap.String("path", n.Path))
				continue
			}
			if nativeDirServerPathExcluded(p, domain.NativeDirKindNote) ||
				nativeDirInternalExcluded(p, m.IncludeSettings) ||
				nativeDirExcluded(m.ExcludePatterns, p) {
				continue
			}
			put(&nativeDirServerEntry{
				Kind:      domain.NativeDirKindNote,
				Path:      p,
				PathHash:  n.PathHash,
				ID:        n.ID,
				Hash:      n.ContentHash,
				Revision:  n.Revision,
				Ctime:     n.Ctime,
				Mtime:     n.Mtime,
				Tombstone: n.Action == string(domain.NoteActionDelete),
			})
		}
	}
	if m.IncludeFiles {
		files, err := s.fileSvc.ListByLastTime(ctx, m.UID, &dto.FileSyncRequest{Vault: m.VaultName, LastTime: 0})
		if err != nil {
			return nil, err
		}
		for _, f := range files {
			p, ok := cleanServerPath(f.Path)
			if !ok {
				continue
			}
			if nativeDirServerPathExcluded(p, domain.NativeDirKindFile) ||
				nativeDirInternalExcluded(p, m.IncludeSettings) ||
				nativeDirExcluded(m.ExcludePatterns, p) {
				continue
			}
			put(&nativeDirServerEntry{
				Kind:      domain.NativeDirKindFile,
				Path:      p,
				PathHash:  f.PathHash,
				ID:        f.ID,
				Hash:      f.ContentHash,
				Revision:  f.Revision,
				Ctime:     f.Ctime,
				Mtime:     f.Mtime,
				Tombstone: f.Action == string(domain.FileActionDelete),
			})
		}
	}
	if m.IncludeSettings {
		settings, err := s.settingSvc.ListByLastTime(ctx, m.UID, &dto.SettingSyncRequest{Vault: m.VaultName, LastTime: 0})
		if err != nil {
			return nil, err
		}
		for _, st := range settings {
			p, ok := cleanServerPath(st.Path)
			if !ok {
				continue
			}
			if nativeDirServerPathExcluded(p, domain.NativeDirKindSetting) ||
				nativeDirInternalExcluded(p, m.IncludeSettings) ||
				nativeDirExcluded(m.ExcludePatterns, p) {
				continue
			}
			put(&nativeDirServerEntry{
				Kind:      domain.NativeDirKindSetting,
				Path:      p,
				PathHash:  st.PathHash,
				ID:        st.ID,
				Hash:      st.ContentHash,
				Revision:  st.Revision,
				Ctime:     st.Ctime,
				Mtime:     st.Mtime,
				Tombstone: st.Action == string(domain.SettingActionDelete),
			})
		}
	}
	if m.IncludeFolders {
		folders, err := s.folderSvc.ListByUpdatedTimestamp(ctx, m.UID, m.VaultName, 0)
		if err != nil {
			return nil, err
		}
		for _, f := range folders {
			p := strings.Trim(filepath.ToSlash(f.Path), "/")
			if p == "" {
				continue
			}
			cleaned, ok := cleanServerPath(p)
			if !ok {
				continue
			}
			if nativeDirInternalExcluded(cleaned, m.IncludeSettings) || nativeDirExcluded(m.ExcludePatterns, cleaned) {
				continue
			}
			put(&nativeDirServerEntry{
				Kind:      domain.NativeDirKindFolder,
				Path:      cleaned,
				PathHash:  f.PathHash,
				ID:        f.ID,
				Revision:  f.Revision,
				Ctime:     f.Ctime,
				Mtime:     f.Mtime,
				Tombstone: f.Action == string(domain.FolderActionDelete),
			})
		}
	}
	return out, nil
}

// nativeDirHashBytes hashes raw bytes according to the FNS contract for kind:
// notes use UTF-16 rolling hash (EncodeHash32), attachments and disk settings
// use raw-byte rolling hash (EncodeHash32Bytes).
// nativeDirHashBytes 按 FNS 约定计算哈希：笔记使用 UTF-16 滚动哈希（EncodeHash32），
// 附件与落盘配置使用原始字节哈希（EncodeHash32Bytes）。
func nativeDirHashBytes(data []byte, kind string) string {
	if kind == domain.NativeDirKindNote {
		return util.EncodeHash32(string(data))
	}
	return util.EncodeHash32Bytes(data)
}

// nativeDirHashFile hashes the file at abs according to kind. Notes are hashed
// as UTF-16 text; attachments and settings use sampled raw-byte hashing so
// large attachments do not get loaded whole into memory.
// nativeDirHashFile 按资源类型计算本地文件哈希：笔记按 UTF-16 文本哈希，附件与
// 配置使用分段原始字节哈希，避免大附件整文件读入内存。
func nativeDirHashFile(abs, kind string) (string, error) {
	if kind == domain.NativeDirKindNote {
		data, err := os.ReadFile(abs)
		if err != nil {
			return "", err
		}
		return util.EncodeHash32(string(data)), nil
	}
	return util.EncodeHash32File(abs)
}

// collectLocalInventory walks the mapping target and hashes every regular file.
// Symlinks are reported and never followed; internal bookkeeping, .git, .trash,
// legacy CLI state and configured excludes are skipped.
// collectLocalInventory 遍历映射目标并为每个普通文件计算哈希。符号链接只记录
// 告警、绝不跟随；内部簿记目录、.git、.trash、旧 CLI 状态与排除模式跳过。
func (s *nativeDirService) collectLocalInventory(m *domain.NativeDirMapping) (map[string]*nativeDirLocalEntry, int, error) {
	rootInfo, statErr := os.Lstat(m.Path)
	if statErr != nil {
		return nil, 0, statErr
	}
	if rootInfo.Mode()&os.ModeSymlink != 0 || !rootInfo.IsDir() {
		return nil, 0, fmt.Errorf("mapping target %q is a symlink or not a directory", m.Path)
	}

	out := make(map[string]*nativeDirLocalEntry)
	totalFiles := 0

	err := filepath.WalkDir(m.Path, func(abs string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			if os.IsPermission(walkErr) {
				s.logger.Warn("native directory: permission denied while scanning", zap.String("path", abs))
				if d != nil && d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			return walkErr
		}
		rel, err := filepath.Rel(m.Path, abs)
		if err != nil || rel == "." {
			return nil
		}
		rel = filepath.ToSlash(rel)
		if nativeDirInternalExcluded(rel, m.IncludeSettings) || nativeDirExcluded(m.ExcludePatterns, rel) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		if info.Mode()&os.ModeSymlink != 0 {
			s.logger.Warn("native directory: skip symlink", zap.String("path", rel))
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			if m.IncludeFolders {
				out[rel] = &nativeDirLocalEntry{Path: rel, Abs: abs, IsDir: true, Mtime: info.ModTime().UnixMilli()}
			}
			return nil
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		kind, ok := nativeDirClassifyLocal(rel, m)
		if !ok {
			return nil
		}
		hash, err := nativeDirHashFile(abs, kind)
		if err != nil {
			s.logger.Warn("native directory: hash local file failed", zap.String("path", rel), zap.Error(err))
			return nil
		}
		totalFiles++
		out[rel] = &nativeDirLocalEntry{
			Path:  rel,
			Abs:   abs,
			Hash:  hash,
			Size:  info.Size(),
			Mtime: info.ModTime().UnixMilli(),
		}
		return nil
	})
	if err != nil {
		return nil, 0, err
	}
	return out, totalFiles, nil
}

// nativeDirClassifyLocal decides which resource kind a local path represents.
// .obsidian/* only participates when settings are included; .md is a note;
// everything else is an attachment.
// nativeDirClassifyLocal 判断本地路径代表的资源类型。.obsidian/* 仅在包含配置时
// 参与；.md 是笔记；其余是附件。
func nativeDirClassifyLocal(rel string, m *domain.NativeDirMapping) (string, bool) {
	lower := strings.ToLower(rel)
	if strings.HasPrefix(lower, ".obsidian/") {
		if !m.IncludeSettings {
			return "", false
		}
		return domain.NativeDirKindSetting, true
	}
	if strings.HasSuffix(lower, ".md") {
		if !m.IncludeNotes {
			return "", false
		}
		return domain.NativeDirKindNote, true
	}
	if !m.IncludeFiles {
		return "", false
	}
	return domain.NativeDirKindFile, true
}

// nativeDirServerPathExcluded keeps one filesystem location per resource kind:
// settings are only the .obsidian/ tree, notes/files never include .obsidian/ or
// .git/, and virtual _localStorage/ settings never touch disk.
// nativeDirServerPathExcluded 保证每种资源只对应一个文件系统位置：配置仅限
// .obsidian/ 树，笔记/附件不含 .obsidian/ 或 .git/ 路径，虚拟 _localStorage/
// 配置不落盘。
func nativeDirServerPathExcluded(p, kind string) bool {
	lower := strings.ToLower(p)
	switch kind {
	case domain.NativeDirKindSetting:
		return !strings.HasPrefix(lower, ".obsidian/")
	case domain.NativeDirKindNote, domain.NativeDirKindFile:
		return strings.HasPrefix(lower, ".obsidian/") || lower == ".git" || strings.HasPrefix(lower, ".git/")
	}
	return false
}

func nativeDirKindEnabled(m *domain.NativeDirMapping, kind string) bool {
	switch kind {
	case domain.NativeDirKindNote:
		return m.IncludeNotes
	case domain.NativeDirKindFile:
		return m.IncludeFiles
	case domain.NativeDirKindSetting:
		return m.IncludeSettings
	case domain.NativeDirKindFolder:
		return m.IncludeFolders
	}
	return false
}

// nativeDirInternalExcluded reports paths owned by the mirror itself, git,
// legacy CLI state, temp files, trash, system junk or volatile Obsidian files.
// nativeDirInternalExcluded 判断应无条件或按默认规则排除的内部/系统路径。
func nativeDirInternalExcluded(rel string, includeSettings bool) bool {
	rel = strings.Trim(filepath.ToSlash(rel), "/")
	if rel == "" {
		return false
	}
	if util.IsSystemJunkPath(rel) {
		return true
	}
	lower := strings.ToLower(rel)
	for _, seg := range strings.Split(lower, "/") {
		if seg == nativeDirInternalDir || seg == ".git" || seg == ".trash" ||
			seg == ".fns_state.json" || seg == ".fns-native-mirror.json" ||
			strings.Contains(seg, ".fns-tmp-") {
			return true
		}
	}
	if lower == ".obsidian" || strings.HasPrefix(lower, ".obsidian/") {
		if !includeSettings {
			return true
		}
		if strings.HasPrefix(lower, ".obsidian/") {
			rest := strings.TrimPrefix(lower, ".obsidian/")
			if !strings.Contains(rest, "/") {
				if ok, err := path.Match("workspace*.json", rest); err == nil && ok {
					return true
				}
			}
		}
	}
	return false
}

func nativeDirExcluded(patterns []string, rel string) bool {
	rel = strings.Trim(filepath.ToSlash(rel), "/")
	if rel == "" {
		return false
	}
	relSegs := strings.Split(rel, "/")
	for _, pattern := range patterns {
		pattern = strings.TrimSpace(filepath.ToSlash(pattern))
		pattern = strings.Trim(pattern, "/")
		if pattern == "" {
			continue
		}
		if pattern == rel || strings.HasPrefix(rel, pattern+"/") {
			return true
		}
		if strings.Contains(pattern, "**") {
			if matchGlobSegments(strings.Split(pattern, "/"), relSegs) {
				return true
			}
			continue
		}
		if ok, err := path.Match(pattern, rel); err == nil && ok {
			return true
		}
		if !strings.Contains(pattern, "/") {
			for _, seg := range relSegs {
				if ok, err := path.Match(pattern, seg); err == nil && ok {
					return true
				}
			}
		}
	}
	return false
}

func matchGlobSegments(pat, rel []string) bool {
	if len(pat) == 0 {
		return len(rel) == 0
	}
	if pat[0] == "**" {
		for len(pat) > 1 && pat[1] == "**" {
			pat = pat[1:]
		}
		if len(pat) == 1 {
			return true
		}
		for i := 0; i <= len(rel); i++ {
			if matchGlobSegments(pat[1:], rel[i:]) {
				return true
			}
		}
		return false
	}
	if len(rel) == 0 {
		return false
	}
	ok, err := path.Match(pat[0], rel[0])
	if err != nil || !ok {
		return false
	}
	return matchGlobSegments(pat[1:], rel[1:])
}

// ---------------- planning ----------------

func (s *nativeDirService) loadItems(ctx context.Context, mappingID uint64) (map[string]*domain.NativeDirItem, error) {
	rows, err := s.repo.ListItems(ctx, mappingID)
	if err != nil {
		return nil, err
	}
	out := make(map[string]*domain.NativeDirItem, len(rows))
	for _, item := range rows {
		out[item.Path] = item
	}
	return out, nil
}

// buildPlan compares server, local and baseline state and decides one action per
// path. It never writes anything; preview, reconcile and adoption all share it.
// buildPlan 对比服务端、本地与基线状态，为每条路径决定一个动作。它不写任何东西；
// 预检、对账与接管共用这套判断。
func (s *nativeDirService) buildPlan(ctx context.Context, m *domain.NativeDirMapping, server map[string]*nativeDirServerEntry, local map[string]*nativeDirLocalEntry, items map[string]*domain.NativeDirItem) (*nativeDirPlan, error) {
	pending, err := s.repo.ListPendingConflictPaths(ctx, m.ID)
	if err != nil {
		return nil, err
	}
	plan := &nativeDirPlan{Total: len(local), Pending: pending}

	paths := make(map[string]struct{}, len(server)+len(local)+len(items))
	for p := range server {
		paths[p] = struct{}{}
	}
	for p := range local {
		paths[p] = struct{}{}
	}
	for p := range items {
		paths[p] = struct{}{}
	}
	ordered := make([]string, 0, len(paths))
	for p := range paths {
		ordered = append(ordered, p)
	}
	sort.Strings(ordered)

	for _, p := range ordered {
		if nativeDirInternalExcluded(p, m.IncludeSettings) || nativeDirExcluded(m.ExcludePatterns, p) {
			continue
		}
		se := server[p]
		le := local[p]
		item := items[p]
		live := se != nil && !se.Tombstone
		kind := ""
		switch {
		case se != nil:
			kind = se.Kind
		case item != nil:
			kind = item.Kind
		case le != nil:
			kind = nativeDirKindOfLocal(le, m)
		}
		if kind == "" || !nativeDirKindEnabled(m, kind) {
			continue
		}
		if pending[p] {
			plan.Actions = append(plan.Actions, &nativeDirPlanAction{
				Action: nativeDirPlanConflict, Path: p, Kind: kind,
				Reason: "conflict already pending", Server: se, Local: le, Item: item,
			})
			continue
		}

		switch {
		case live && le != nil:
			plan.Actions = append(plan.Actions, s.planBothPresent(m, p, kind, se, le, item))
		case live && le == nil:
			plan.Actions = append(plan.Actions, s.planServerOnly(m, p, kind, se, item))
		case !live && le != nil:
			plan.Actions = append(plan.Actions, s.planLocalOnly(m, p, kind, se, le, item))
		default: // neither side present
			if item != nil {
				plan.Actions = append(plan.Actions, &nativeDirPlanAction{Action: nativeDirPlanPrune, Path: p, Kind: kind, Item: item})
			}
		}
	}

	// Retain parent folders on the server whenever any active child action remains beneath them.
	// 只要某目录下仍有存活的子项动作，就保留服务端父目录而不回传删除。
	activePrefixes := make(map[string]bool)
	for _, act := range plan.Actions {
		keepsChild := false
		switch act.Action {
		case nativeDirPlanSync, nativeDirPlanMaterialize, nativeDirPlanMkdir, nativeDirPlanUpload, nativeDirPlanConflict, nativeDirPlanRename:
			keepsChild = true
		case nativeDirPlanIgnore:
			keepsChild = act.Local != nil || (act.Server != nil && !act.Server.Tombstone)
		}
		if !keepsChild {
			continue
		}
		for dir := path.Dir(act.Path); dir != "." && dir != ""; dir = path.Dir(dir) {
			activePrefixes[dir] = true
		}
	}
	for _, act := range plan.Actions {
		if act.Kind == domain.NativeDirKindFolder && act.Action == nativeDirPlanDeleteServer && activePrefixes[act.Path] {
			act.Action = nativeDirPlanMkdir
			act.Reason = "has_active_children"
		}
	}

	for _, action := range plan.Actions {
		if action.Kind == domain.NativeDirKindFolder {
			continue
		}
		if action.Action == nativeDirPlanDeleteLocal || action.Action == nativeDirPlanDeleteServer {
			plan.Deletions++
		}
	}
	return plan, nil
}

func nativeDirKindOfLocal(le *nativeDirLocalEntry, m *domain.NativeDirMapping) string {
	if le == nil {
		return ""
	}
	if le.IsDir {
		return domain.NativeDirKindFolder
	}
	kind, _ := nativeDirClassifyLocal(le.Path, m)
	return kind
}

func (s *nativeDirService) planBothPresent(m *domain.NativeDirMapping, p, kind string, se *nativeDirServerEntry, le *nativeDirLocalEntry, item *domain.NativeDirItem) *nativeDirPlanAction {
	base := &nativeDirPlanAction{Path: p, Kind: kind, Server: se, Local: le, Item: item}
	if (kind == domain.NativeDirKindFolder && !le.IsDir) || (kind != domain.NativeDirKindFolder && le.IsDir) {
		base.Action = nativeDirPlanConflict
		base.Reason = "type_mismatch"
		return base
	}
	if kind == domain.NativeDirKindFolder {
		base.Action = nativeDirPlanSync
		return base
	}
	if se.Hash != "" && se.Hash == le.Hash {
		base.Action = nativeDirPlanSync
		return base
	}
	if item == nil {
		base.Action = nativeDirPlanConflict
		base.Reason = dto.SyncConflictReasonNoBaseline
		return base
	}
	if item.State == domain.NativeDirItemStateConflict || item.State == domain.NativeDirItemStateServerOnly || item.State == domain.NativeDirItemStateLocalOnly {
		base.Action = nativeDirPlanConflict
		base.Reason = dto.SyncConflictReasonNoBaseline
		return base
	}
	itemBase := item.BaseHash
	switch {
	case itemBase == "":
		base.Action = nativeDirPlanConflict
		base.Reason = dto.SyncConflictReasonNoBaseline
	case le.Hash == itemBase && se.Hash != itemBase:
		base.Action = nativeDirPlanMaterialize
		base.Reason = "server_changed"
	case se.Hash == itemBase && le.Hash != itemBase:
		if m.Mode == domain.NativeDirModeBidirectional {
			base.Action = nativeDirPlanUpload
			base.Reason = "local_changed"
		} else {
			base.Action = nativeDirPlanIgnore
			base.Reason = "readonly: local change ignored"
		}
	default:
		base.Action = nativeDirPlanConflict
		base.Reason = dto.SyncConflictReasonBothModified
	}
	return base
}

func (s *nativeDirService) planServerOnly(m *domain.NativeDirMapping, p, kind string, se *nativeDirServerEntry, item *domain.NativeDirItem) *nativeDirPlanAction {
	base := &nativeDirPlanAction{Path: p, Kind: kind, Server: se, Item: item}
	if kind == domain.NativeDirKindFolder {
		if item != nil && item.State == domain.NativeDirItemStateSynced && m.Mode == domain.NativeDirModeBidirectional {
			base.Action = nativeDirPlanDeleteServer
			base.Reason = "local_deleted"
			return base
		}
		base.Action = nativeDirPlanMkdir
		return base
	}
	if item != nil && item.State == domain.NativeDirItemStateServerOnly {
		base.Action = nativeDirPlanMaterialize
		base.Reason = "adopted_remote"
		return base
	}
	if item != nil && item.BaseHash != "" && se.Hash == item.BaseHash {
		if m.Mode == domain.NativeDirModeBidirectional {
			base.Action = nativeDirPlanDeleteServer
			base.Reason = "local_deleted"
		} else {
			base.Action = nativeDirPlanMaterialize
			base.Reason = "readonly: restore local copy"
		}
		return base
	}
	if item != nil && item.BaseHash != "" && se.Hash != item.BaseHash {
		base.Action = nativeDirPlanConflict
		base.Reason = dto.SyncConflictReasonLocalDeleted
		return base
	}
	base.Action = nativeDirPlanMaterialize
	return base
}

func (s *nativeDirService) planLocalOnly(m *domain.NativeDirMapping, p, kind string, se *nativeDirServerEntry, le *nativeDirLocalEntry, item *domain.NativeDirItem) *nativeDirPlanAction {
	base := &nativeDirPlanAction{Path: p, Kind: kind, Server: se, Local: le, Item: item}
	serverDeleted := se != nil && se.Tombstone
	if kind == domain.NativeDirKindFolder {
		if serverDeleted {
			if le.IsDir && nativeDirDirEmpty(le.Abs) {
				base.Action = nativeDirPlanRmdir
				base.Reason = "server_deleted"
				return base
			}
			base.Action = nativeDirPlanIgnore
			return base
		}
		if item == nil || item.State == domain.NativeDirItemStateLocalOnly {
			if m.Mode == domain.NativeDirModeBidirectional {
				base.Action = nativeDirPlanUpload
				base.Reason = "local_folder"
				return base
			}
			base.Action = nativeDirPlanIgnore
			base.Reason = "readonly: local only"
			return base
		}
		if le.IsDir && nativeDirDirEmpty(le.Abs) {
			base.Action = nativeDirPlanRmdir
			return base
		}
		base.Action = nativeDirPlanIgnore
		return base
	}
	if item != nil {
		if serverDeleted {
			if item.BaseHash != "" && le.Hash == item.BaseHash {
				base.Action = nativeDirPlanDeleteLocal
				base.Reason = "server_deleted"
			} else {
				base.Action = nativeDirPlanConflict
				base.Reason = dto.SyncConflictReasonRemoteDeleted
			}
			return base
		}
		if item.BaseHash == "" {
			if m.Mode == domain.NativeDirModeBidirectional {
				base.Action = nativeDirPlanUpload
				base.Reason = "local_only"
			} else {
				base.Action = nativeDirPlanIgnore
				base.Reason = "readonly: local only"
			}
			return base
		}
		base.Action = nativeDirPlanConflict
		base.Reason = dto.SyncConflictReasonServerMissing
		return base
	}
	if serverDeleted {
		base.Action = nativeDirPlanConflict
		base.Reason = dto.SyncConflictReasonRemoteDeleted
		return base
	}
	if m.Mode == domain.NativeDirModeBidirectional {
		base.Action = nativeDirPlanUpload
		base.Reason = "local_only"
	} else {
		base.Action = nativeDirPlanIgnore
		base.Reason = "readonly: local only"
	}
	return base
}

func nativeDirDirEmpty(abs string) bool {
	entries, err := os.ReadDir(abs)
	return err == nil && len(entries) == 0
}

// ---------------- preview ----------------

// collectLocalForScanOrAdopt gathers local entries, treating a not-yet-created
// target directory as empty before the mapping is adopted.
// collectLocalForScanOrAdopt 采集本地清单；未接管前目标目录尚不存在时按空目录处理。
func (s *nativeDirService) collectLocalForScanOrAdopt(m *domain.NativeDirMapping) (map[string]*nativeDirLocalEntry, int, error) {
	local, total, err := s.collectLocalInventory(m)
	if err != nil && !m.Initialized && errors.Is(err, fs.ErrNotExist) {
		return make(map[string]*nativeDirLocalEntry), 0, nil
	}
	return local, total, err
}

type noteLegacyHashRealigner interface {
	RealignLegacyContentHash(ctx context.Context, uid int64, vault, path, pathHash, expectedLegacyHash, canonicalHash string) (bool, error)
}

// realignLegacyNoteHashes detects live notes whose stored server content_hash still uses
// the legacy FastNodeSync-CLI codepoint hash while the local file matches the exact same
// body hashed in UTF-16. When persist is true, it atomically realigns the note row in DB
// and clears any false pending conflict created by that historical hash mismatch.
// realignLegacyNoteHashes 检测库中仍存旧版码点 content_hash、但本地文件正文完全一致的
// 非 BMP 笔记；persist 为 true 时通过 CAS 原地校正库内哈希并清理由此产生的假冲突。
func (s *nativeDirService) realignLegacyNoteHashes(
	ctx context.Context,
	m *domain.NativeDirMapping,
	server map[string]*nativeDirServerEntry,
	local map[string]*nativeDirLocalEntry,
	persist bool,
) {
	if s.noteSvc == nil || m == nil || !m.IncludeNotes {
		return
	}
	realignedPaths := make(map[string]bool)
	for p, se := range server {
		if se == nil || se.Tombstone || se.Kind != domain.NativeDirKindNote || se.Hash == "" {
			continue
		}
		le := local[p]
		if le == nil || le.IsDir || le.Hash == "" || se.Hash == le.Hash {
			continue
		}
		pathHash := firstNonEmpty(se.PathHash, util.EncodeHash32(se.Path))
		note, err := s.noteSvc.Get(ctx, m.UID, &dto.NoteGetRequest{
			Vault:    m.VaultName,
			Path:     se.Path,
			PathHash: pathHash,
		})
		if err != nil || note == nil || !util.HasNonBMPRune(note.Content) {
			continue
		}
		canonical := util.EncodeHash32(note.Content)
		legacy := util.EncodeHash32Codepoint(note.Content)
		if legacy == canonical || se.Hash != legacy || canonical != le.Hash {
			continue
		}
		if persist {
			if realigner, ok := any(s.noteSvc).(noteLegacyHashRealigner); ok {
				aligned, rerr := realigner.RealignLegacyContentHash(ctx, m.UID, m.VaultName, se.Path, pathHash, legacy, canonical)
				if rerr != nil {
					s.logger.Warn("native directory: realign legacy note hash failed",
						zap.Uint64("mappingId", m.ID), zap.String("path", p), zap.Error(rerr))
					continue
				}
				if !aligned {
					continue
				}
			}
			realignedPaths[p] = true
		}
		se.Hash = canonical
	}
	if !persist || len(realignedPaths) == 0 {
		return
	}
	conflicts, err := s.repo.ListConflicts(ctx, m.ID, domain.NativeDirConflictStatePending)
	if err != nil {
		s.logger.Warn("native directory: list conflicts for legacy hash cleanup failed",
			zap.Uint64("mappingId", m.ID), zap.Error(err))
		return
	}
	for _, c := range conflicts {
		if c != nil && c.Kind == domain.NativeDirKindNote && realignedPaths[c.Path] {
			if derr := s.repo.DeleteConflict(ctx, c.ID); derr != nil {
				s.logger.Warn("native directory: delete false legacy hash conflict failed",
					zap.Uint64("mappingId", m.ID), zap.Uint64("conflictId", c.ID), zap.Error(derr))
			}
		}
	}
}

// previewScan computes the diff without touching disk or the database.
// previewScan 计算差异，不写磁盘、不改数据库。
func (s *nativeDirService) previewScan(ctx context.Context, m *domain.NativeDirMapping) (*dto.NativeDirectoryScanPreview, error) {
	server, err := s.collectServerInventory(ctx, m)
	if err != nil {
		return nil, err
	}
	local, _, err := s.collectLocalForScanOrAdopt(m)
	if err != nil {
		return nil, err
	}
	s.realignLegacyNoteHashes(ctx, m, server, local, false)
	items, err := s.loadItems(ctx, m.ID)
	if err != nil {
		return nil, err
	}
	plan, err := s.buildPlan(ctx, m, server, local, items)
	if err != nil {
		return nil, err
	}
	return nativeDirPlanPreview(plan), nil
}

const nativeDirPreviewEntryLimit = 500

func nativeDirPlanPreview(plan *nativeDirPlan) *dto.NativeDirectoryScanPreview {
	out := &dto.NativeDirectoryScanPreview{Entries: make([]*dto.NativeDirectoryScanEntry, 0, nativeDirPreviewEntryLimit)}
	for _, a := range plan.Actions {
		entry := &dto.NativeDirectoryScanEntry{Path: a.Path, Kind: a.Kind, Action: nativeDirPreviewAction(a.Action), Reason: a.Reason}
		if a.Local != nil {
			entry.LocalHash = a.Local.Hash
		}
		if a.Server != nil {
			entry.ServerHash = a.Server.Hash
		}
		switch a.Action {
		case nativeDirPlanMaterialize, nativeDirPlanMkdir:
			out.RemoteOnlyCount++
		case nativeDirPlanUpload:
			out.LocalOnlyCount++
		case nativeDirPlanConflict:
			out.ConflictCount++
		case nativeDirPlanSync:
			out.MatchedCount++
		case nativeDirPlanIgnore:
			if a.Reason == "readonly: local only" {
				out.LocalOnlyCount++
			} else {
				out.MatchedCount++
			}
		default:
			out.MatchedCount++
		}
		if len(out.Entries) < nativeDirPreviewEntryLimit {
			out.Entries = append(out.Entries, entry)
		} else {
			out.Truncated = true
		}
	}
	return out
}

func nativeDirPreviewAction(action string) string {
	switch action {
	case nativeDirPlanMaterialize:
		return "create_local"
	case nativeDirPlanMkdir:
		return "create_dir"
	case nativeDirPlanUpload:
		return "upload"
	case nativeDirPlanDeleteLocal:
		return "delete_local"
	case nativeDirPlanDeleteServer:
		return "delete_server"
	case nativeDirPlanRmdir:
		return "remove_dir"
	case nativeDirPlanSync:
		return "in_sync"
	case nativeDirPlanIgnore:
		return "ignored"
	case nativeDirPlanConflict:
		return "conflict"
	case nativeDirPlanPrune:
		return "prune"
	}
	return action
}

// ---------------- adoption ----------------

// adopt writes baselines only, never contents: equal sides get a common base,
// differing or single-sided paths get an empty base, and differences that exist
// on both sides are surfaced as conflicts instead of silently choosing a winner.
// adopt 只写基线、不改内容：两侧一致时写公共基线；不一致或仅一侧存在时基线留空；
// 两侧都不同则记录为冲突，而不是悄悄选择一方。
func (s *nativeDirService) adopt(ctx context.Context, m *domain.NativeDirMapping) (*dto.NativeDirectoryScanPreview, error) {
	server, err := s.collectServerInventory(ctx, m)
	if err != nil {
		return nil, err
	}
	local, total, err := s.collectLocalForScanOrAdopt(m)
	if err != nil {
		return nil, err
	}
	s.realignLegacyNoteHashes(ctx, m, server, local, true)
	items, err := s.loadItems(ctx, m.ID)
	if err != nil {
		return nil, err
	}
	pending, err := s.repo.ListPendingConflictPaths(ctx, m.ID)
	if err != nil {
		return nil, err
	}

	preview := &dto.NativeDirectoryScanPreview{Entries: make([]*dto.NativeDirectoryScanEntry, 0, nativeDirPreviewEntryLimit)}
	now := time.Now()

	for _, p := range sortedStringSet(server, local) {
		if nativeDirInternalExcluded(p, m.IncludeSettings) || nativeDirExcluded(m.ExcludePatterns, p) {
			continue
		}
		se := server[p]
		le := local[p]
		kind := ""
		if se != nil {
			kind = se.Kind
		} else if le != nil {
			kind = nativeDirKindOfLocal(le, m)
		}
		if kind == "" || !nativeDirKindEnabled(m, kind) {
			continue
		}
		live := se != nil && !se.Tombstone
		item := items[p]
		if item == nil {
			item = &domain.NativeDirItem{MappingID: m.ID, Path: p, Kind: kind}
		}
		item.Kind = kind
		item.UpdatedAt = now
		switch {
		case live && le != nil:
			if (kind == domain.NativeDirKindFolder && !le.IsDir) || (kind != domain.NativeDirKindFolder && le.IsDir) {
				item.ServerHash = se.Hash
				item.ServerRevision = se.Revision
				item.ResourceID = se.ID
				item.ServerMtime = se.Mtime
				item.LocalHash = le.Hash
				item.BaseHash = ""
				item.State = domain.NativeDirItemStateConflict
				preview.ConflictCount++
				addPreviewEntry(preview, p, kind, "conflict", "type_mismatch", le.Hash, se.Hash)
				if !pending[p] {
					if err := s.recordConflict(ctx, m, p, kind, "type_mismatch", item, se, le); err != nil {
						return nil, err
					}
				}
			} else if kind == domain.NativeDirKindFolder {
				item.ServerHash = ""
				item.ServerRevision = se.Revision
				item.ResourceID = se.ID
				item.ServerMtime = se.Mtime
				item.LocalHash = ""
				item.BaseHash = ""
				item.State = domain.NativeDirItemStateSynced
				preview.MatchedCount++
				addPreviewEntry(preview, p, kind, "in_sync", "", "", "")
			} else {
				item.ServerHash = se.Hash
				item.ServerRevision = se.Revision
				item.ResourceID = se.ID
				item.ServerMtime = se.Mtime
				item.LocalHash = le.Hash
				item.LocalMtime = le.Mtime
				item.LocalSize = le.Size
				if se.Hash != "" && se.Hash == le.Hash {
					item.BaseHash = se.Hash
					item.State = domain.NativeDirItemStateSynced
					preview.MatchedCount++
					addPreviewEntry(preview, p, kind, "in_sync", "", le.Hash, se.Hash)
				} else {
					item.BaseHash = ""
					item.State = domain.NativeDirItemStateConflict
					preview.ConflictCount++
					addPreviewEntry(preview, p, kind, "conflict", dto.SyncConflictReasonNoBaseline, le.Hash, se.Hash)
					if !pending[p] {
						if err := s.recordConflict(ctx, m, p, kind, dto.SyncConflictReasonNoBaseline, item, se, le); err != nil {
							return nil, err
						}
					}
				}
			}
		case live && le == nil:
			item.ServerHash = se.Hash
			item.ServerRevision = se.Revision
			item.ResourceID = se.ID
			item.ServerMtime = se.Mtime
			item.LocalHash = ""
			if kind == domain.NativeDirKindFolder {
				item.BaseHash = ""
				item.State = domain.NativeDirItemStateServerOnly
				preview.RemoteOnlyCount++
				addPreviewEntry(preview, p, kind, "create_dir", "", "", "")
			} else {
				item.BaseHash = se.Hash
				item.State = domain.NativeDirItemStateServerOnly
				preview.RemoteOnlyCount++
				addPreviewEntry(preview, p, kind, "create_local", "", "", se.Hash)
			}
		case !live && le != nil:
			item.ServerHash = ""
			item.ServerRevision = ""
			item.ResourceID = 0
			item.ServerMtime = 0
			item.LocalHash = le.Hash
			item.LocalMtime = le.Mtime
			item.LocalSize = le.Size
			item.BaseHash = ""
			if se != nil && se.Tombstone && le.IsDir {
				_ = s.repo.DeleteItem(ctx, m.ID, p)
				if nativeDirDirEmpty(le.Abs) {
					addPreviewEntry(preview, p, kind, "rmdir", "server_deleted", "", "")
				} else {
					addPreviewEntry(preview, p, kind, "ignored", "server_deleted", "", "")
				}
				continue
			} else if se != nil && se.Tombstone && !le.IsDir {
				item.State = domain.NativeDirItemStateConflict
				preview.ConflictCount++
				addPreviewEntry(preview, p, kind, "conflict", dto.SyncConflictReasonRemoteDeleted, le.Hash, "")
				if !pending[p] {
					if err := s.recordConflict(ctx, m, p, kind, dto.SyncConflictReasonRemoteDeleted, item, se, le); err != nil {
						return nil, err
					}
				}
			} else {
				item.State = domain.NativeDirItemStateLocalOnly
				preview.LocalOnlyCount++
				if m.Mode == domain.NativeDirModeBidirectional {
					addPreviewEntry(preview, p, kind, "upload", "local_only", le.Hash, "")
				} else {
					addPreviewEntry(preview, p, kind, "ignored", "readonly: local only", le.Hash, "")
				}
			}
		default:
			_ = s.repo.DeleteItem(ctx, m.ID, p)
			continue
		}
		if le != nil {
			item.LocalMtime = le.Mtime
			item.LocalSize = le.Size
		}
		if se != nil {
			item.PathHash = se.PathHash
		}
		if err := s.repo.UpsertItem(ctx, item); err != nil {
			return nil, err
		}
	}

	// Baselines for paths that exist in neither inventory are stale.
	for p := range items {
		_, serverOK := server[p]
		_, localOK := local[p]
		if !serverOK && !localOK {
			_ = s.repo.DeleteItem(ctx, m.ID, p)
		}
	}
	preview.Truncated = len(preview.Entries) >= nativeDirPreviewEntryLimit
	_ = total
	if err := writeNativeDirMarker(m); err != nil {
		return nil, err
	}
	m.Initialized = true
	m.LastError = ""
	return preview, nil
}

func addPreviewEntry(preview *dto.NativeDirectoryScanPreview, p, kind, action, reason, localHash, serverHash string) {
	if len(preview.Entries) >= nativeDirPreviewEntryLimit {
		return
	}
	preview.Entries = append(preview.Entries, &dto.NativeDirectoryScanEntry{
		Path: p, Kind: kind, Action: action, Reason: reason, LocalHash: localHash, ServerHash: serverHash,
	})
}

func sortedStringSet(a map[string]*nativeDirServerEntry, b map[string]*nativeDirLocalEntry) []string {
	set := make(map[string]struct{}, len(a)+len(b))
	for p := range a {
		set[p] = struct{}{}
	}
	for p := range b {
		set[p] = struct{}{}
	}
	out := make([]string, 0, len(set))
	for p := range set {
		out = append(out, p)
	}
	sort.Strings(out)
	return out
}

// recordConflict persists (once per pending path) a conflict row.
// recordConflict 为每条待处理路径持久化一条冲突（已存在则跳过）。
func (s *nativeDirService) recordConflict(ctx context.Context, m *domain.NativeDirMapping, p, kind, reason string, item *domain.NativeDirItem, se *nativeDirServerEntry, le *nativeDirLocalEntry) error {
	c := &domain.NativeDirConflict{
		MappingID: m.ID,
		Path:      p,
		Kind:      kind,
		Reason:    reason,
		State:     domain.NativeDirConflictStatePending,
	}
	if item != nil {
		c.BaseHash = item.BaseHash
	}
	if se != nil {
		c.ServerHash = se.Hash
		c.ServerRevision = se.Revision
	}
	if le != nil {
		c.LocalHash = le.Hash
	}
	if err := s.repo.CreateConflict(ctx, c); err != nil {
		return err
	}
	if item != nil && item.State != domain.NativeDirItemStateConflict {
		item.State = domain.NativeDirItemStateConflict
		if err := s.repo.UpsertItem(ctx, item); err != nil {
			return err
		}
	}
	return nil
}
