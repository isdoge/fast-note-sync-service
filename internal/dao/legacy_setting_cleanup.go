package dao

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/haierkeys/fast-note-sync-service/internal/domain"
	"github.com/haierkeys/fast-note-sync-service/internal/model"
	"github.com/haierkeys/fast-note-sync-service/pkg/timex"
	"gorm.io/gorm"
)

// WithExistingTenantsOnly 禁止清理命令在连接时自动创建 PostgreSQL schema 或 MySQL 数据库。
func WithExistingTenantsOnly() DaoOption {
	return func(d *Dao) {
		d.schemaEnsurer = func(string) error { return nil }
		d.databaseEnsurer = func(string) error { return nil }
	}
}

// SQLite 打开不存在的分库会创建空文件。先检查分库是否存在，已打开的连接直接复用。
func (d *Dao) cleanupDB(key string) (*gorm.DB, error) {
	cfg := d.resolveConfig(key)
	if cfg.Type == "sqlite" {
		d.mu.RLock()
		_, cached := d.KeyDb[key]
		d.mu.RUnlock()
		if !cached {
			ext := filepath.Ext(cfg.Path)
			path := strings.TrimSuffix(cfg.Path, ext) + "_" + key + ext
			if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
				return nil, nil
			} else if err != nil {
				return nil, err
			}
		}
	}
	db := d.ResolveDB(key)
	if db == nil {
		return nil, fmt.Errorf("database unavailable: %s", key)
	}
	return db, nil
}

// LegacySettingCleanupOptions controls the one-off cleanup of client-excluded
// setting rows that remain in historical server databases.
// LegacySettingCleanupOptions 控制一次性清理客户端排除规则遗留的配置行。
type LegacySettingCleanupOptions struct {
	Patterns       []string
	Vault          string
	UIDs           []int64
	DryRun         bool
	BackupPath     string
	IncludeDeleted bool
}

// LegacySettingCleanupRow is a matched setting row returned in the result.
// LegacySettingCleanupRow 是结果里返回的命中配置行。
type LegacySettingCleanupRow struct {
	UID              int64  `json:"uid"`
	VaultID          int64  `json:"vaultId"`
	ID               int64  `json:"id"`
	Action           string `json:"action"`
	Rename           int64  `json:"rename,omitempty"`
	ContentPurged    int64  `json:"contentPurged,omitempty"`
	Revision         string `json:"revision,omitempty"`
	Path             string `json:"path"`
	PathHash         string `json:"pathHash,omitempty"`
	ContentHash      string `json:"contentHash,omitempty"`
	Size             int64  `json:"size,omitempty"`
	Mtime            int64  `json:"mtime,omitempty"`
	Ctime            int64  `json:"ctime,omitempty"`
	UpdatedTimestamp int64  `json:"updatedTimestamp,omitempty"`
}

type legacySettingBackupRecord struct {
	LegacySettingCleanupRow
	// Content 始终写出（含空正文），以便恢复时区分“空正文”与“字段缺失”。
	// 文件缺失时以行内 content 列作为惰性迁移兜底。
	// Content is always emitted, even when empty, so a restore can tell an empty
	// body from a missing field. The in-row content column is only the fallback
	// source when the file is missing.
	Content string                `json:"content"`
	History []legacyHistoryBackup `json:"history,omitempty"`
}

// 旧记录可能没有时间。用可空指针承接 JSON null，不让 timex.Time 将它当成日期解析。
type legacyHistoryBackup struct {
	model.SettingHistory
	CreatedAt *timex.Time `json:"createdAt,omitempty"`
	UpdatedAt *timex.Time `json:"updatedAt,omitempty"`
}

// LegacySettingCleanupResult summarizes a dry-run or actual cleanup.
// LegacySettingCleanupResult 汇总 dry-run 或正式清理的结果。
type LegacySettingCleanupResult struct {
	DryRun     bool                      `json:"dryRun"`
	Matched    int                       `json:"matched"`
	Deleted    int                       `json:"deleted"`
	BackupFile string                    `json:"backupFile,omitempty"`
	ByUID      map[int64]int             `json:"byUid"`
	Rows       []LegacySettingCleanupRow `json:"rows"`
	// SkippedUIDs 列出没有 setting 表（从未同步过设置）的用户；这是正常状态，
	// 不是警告。
	// SkippedUIDs lists users without a setting table (never synced settings);
	// this is a normal state, not a warning.
	SkippedUIDs []int64  `json:"skippedUids,omitempty"`
	Warnings    []string `json:"warnings,omitempty"`
}

type legacySettingMatch struct {
	row     LegacySettingCleanupRow
	content string
	history []model.SettingHistory
	// contentMissing 为 true 时表示正文既无文件也无行内内容，不能安全删除。
	// contentMissing marks rows whose body is in neither the file nor the row, so
	// they must not be deleted.
	contentMissing bool
	// notLossless 为 true 时表示正文含无法经 JSON 无损往返的字节（如孤立 UTF-8
	// 代理项），备份会失真，因此不删除。
	// notLossless marks a body containing bytes that cannot round-trip through
	// JSON losslessly (e.g. a lone UTF-8 surrogate); the backup would be
	// distorted, so the row is kept.
	notLossless bool
}

// CleanupLegacySettings finds setting rows matching client-side exclusion
// patterns, writes a restorable JSONL backup first, then deletes matching rows
// and their content folders. Re-running after a successful cleanup matches 0.
//
// Deletion is never implicit: a non-dry run requires at least one compiled pattern
// and an exclusive backup path. The backup is written with O_EXCL and 0600 before
// any row is touched; any write/flush failure aborts with the partial file removed.
// Each user's rows are deleted in one transaction that also re-checks the
// revision (or legacy updated_timestamp) taken during the scan, so a row changed concurrently
// is left in place and reported instead of being removed.
// CleanupLegacySettings 查找匹配客户端排除规则的配置行，先写出可恢复的 JSONL 备份，
// 再删除命中的行与内容目录。清理成功后再次运行匹配数为 0。
//
// 删除绝不隐式发生：正式运行必须传至少一个可编译的正则与独占的备份路径。
// 备份在改动任何行之前以 O_EXCL、0600 写出；写入或刷盘失败时中止并删除半成品文件。
// 每个用户的行在一个事务内删除，并复核扫描时取得的版本，旧行回退到更新时间，
// 并发被改动的行会保留并报告，而不会被删除。
func (d *Dao) CleanupLegacySettings(ctx context.Context, opts LegacySettingCleanupOptions) (*LegacySettingCleanupResult, error) {
	if len(opts.Patterns) == 0 {
		return nil, errors.New("at least one --pattern is required")
	}
	patterns := make([]*regexp.Regexp, 0, len(opts.Patterns))
	for _, raw := range opts.Patterns {
		if strings.TrimSpace(raw) == "" {
			return nil, errors.New("empty --pattern is not allowed")
		}
		re, err := regexp.Compile(raw)
		if err != nil {
			return nil, fmt.Errorf("invalid --pattern %q: %w", raw, err)
		}
		patterns = append(patterns, re)
	}
	if !opts.DryRun && strings.TrimSpace(opts.BackupPath) == "" {
		return nil, errors.New("backup path is required before deleting matched settings")
	}

	uids := append([]int64(nil), opts.UIDs...)
	if len(uids) == 0 {
		var err error
		uids, err = d.listCleanupUserUIDs()
		if err != nil {
			return nil, err
		}
	}

	result := &LegacySettingCleanupResult{
		DryRun:      opts.DryRun,
		ByUID:       make(map[int64]int),
		Rows:        make([]LegacySettingCleanupRow, 0),
		SkippedUIDs: make([]int64, 0),
	}
	matchesByUID := make(map[int64][]legacySettingMatch)

	for _, uid := range uids {
		db, err := d.cleanupDB("user_setting_" + strconv.FormatInt(uid, 10))
		if err != nil {
			return nil, err
		}
		table := model.TableNameSetting
		// 只探测、不迁移：dry-run 与正式运行都不替用户建表。
		// Probe only, never migrate: neither dry-run nor a real run creates tables.
		if db == nil || !db.Migrator().HasTable(table) {
			result.SkippedUIDs = append(result.SkippedUIDs, uid)
			continue
		}
		var vaultID *int64
		if opts.Vault != "" {
			id, found, err := d.lookupCleanupVaultID(ctx, uid, opts.Vault)
			if err != nil {
				return nil, fmt.Errorf("resolve vault %q for uid %d: %w", opts.Vault, uid, err)
			}
			if !found {
				continue
			}
			vaultID = &id
		}
		q := db.WithContext(ctx).Table(table)
		if vaultID != nil {
			q = q.Where("vault_id = ?", *vaultID)
		}
		if !opts.IncludeDeleted {
			q = q.Where("action <> ?", string(domain.SettingActionDelete))
		}
		var rows []LegacySettingCleanupRow
		if err := q.Select("id", "vault_id", "action", "rename", "revision", "path", "path_hash", "content_hash", "content_purged", "size", "mtime", "ctime", "updated_timestamp").
			Order("id").Find(&rows).Error; err != nil {
			return nil, fmt.Errorf("query settings for uid %d: %w", uid, err)
		}
		// setting_history 与 setting 在同一用户分库。只访问已有表，避免走自动迁移。
		hasHistory := !opts.DryRun && db.Migrator().HasTable(model.TableNameSettingHistory)
		for _, row := range rows {
			normalized := strings.ReplaceAll(row.Path, "\\", "/")
			matched := false
			for _, re := range patterns {
				if re.MatchString(normalized) {
					matched = true
					break
				}
			}
			if !matched {
				continue
			}
			row.UID = uid
			m, err := d.loadLegacySettingContent(db.WithContext(ctx), uid, row)
			if err != nil {
				return nil, fmt.Errorf("load content for uid %d setting %d: %w", uid, row.ID, err)
			}
			if hasHistory && !m.contentMissing && !m.notLossless {
				if err := d.loadLegacySettingHistory(db.WithContext(ctx), &m); err != nil {
					return nil, fmt.Errorf("load history for uid %d setting %d: %w", uid, row.ID, err)
				}
			}
			matchesByUID[uid] = append(matchesByUID[uid], m)
			result.Rows = append(result.Rows, row)
			result.ByUID[uid]++
			result.Matched++
		}
	}

	if result.Matched == 0 || opts.DryRun {
		return result, nil
	}

	// 备份不能落在将被删除的内容目录树里（含经软链解析后的真实路径）。
	// The backup must not live inside a content tree that deletion will remove,
	// judged on symlink-resolved real paths.
	if err := backupPathOutsideContentTree(opts.BackupPath); err != nil {
		return nil, err
	}

	if err := writeLegacySettingBackup(opts.BackupPath, uids, matchesByUID); err != nil {
		return nil, err
	}
	result.BackupFile = opts.BackupPath

	for _, uid := range uids {
		matches := matchesByUID[uid]
		if len(matches) == 0 {
			continue
		}
		deleted, skipped, err := d.deleteLegacySettingRows(ctx, uid, matches)
		if err != nil {
			return nil, err
		}
		result.Deleted += deleted
		for _, m := range matches {
			if !skipped[m.row.ID] {
				continue
			}
			reason := "row changed since scan"
			if m.contentMissing {
				reason = "content missing from both file and row"
			} else if m.notLossless {
				reason = "content cannot be encoded losslessly as JSON"
			}
			result.Warnings = append(result.Warnings, fmt.Sprintf("uid=%d id=%d skipped: %s", uid, m.row.ID, reason))
		}
		// 目录只在对应行已删除后清理；事务提交成功才走到这里。
		// Content folders are removed only after their rows are deleted; we get
		// here only after the transaction committed.
		for _, m := range deletedLegacyMatches(matches, skipped) {
			for _, h := range m.history {
				if err := d.RemoveContentFolder(d.GetSettingHistoryFolderPath(uid, h.ID)); err != nil {
					result.Warnings = append(result.Warnings, fmt.Sprintf("uid=%d history=%d content cleanup: %v", uid, h.ID, err))
				}
			}
			if err := d.RemoveContentFolder(d.GetSettingFolderPath(uid, m.row.ID)); err != nil {
				result.Warnings = append(result.Warnings, fmt.Sprintf("uid=%d id=%d content cleanup: %v", uid, m.row.ID, err))
			}
		}
	}

	return result, nil
}

// loadLegacySettingContent reads the row body the same way settingRepository does:
// content.txt first, then the in-row content column as the lazy-migration fallback.
// content_purged rows have no body by design and are treated as empty, not missing.
// loadLegacySettingContent 按 settingRepository 相同的方式读取正文：先读 content.txt，
// 文件缺失时以行内 content 列作为惰性迁移兜底。content_purged 行按设计无正文，
// 视为空而非缺失。
func (d *Dao) loadLegacySettingContent(db *gorm.DB, uid int64, row LegacySettingCleanupRow) (legacySettingMatch, error) {
	m := legacySettingMatch{row: row}
	folder := d.GetSettingFolderPath(uid, row.ID)
	if c, exists, err := d.LoadContentFromFile(folder, "content.txt"); err != nil {
		return m, err
	} else if exists {
		m.content = c
		m.notLossless = !utf8.ValidString(c)
		return m, nil
	}
	if row.ContentPurged != 0 {
		return m, nil
	}
	var inRow string
	err := db.Table(model.TableNameSetting).
		Select("content").Where("id = ?", row.ID).Scan(&inRow).Error
	if err != nil {
		return m, err
	}
	if inRow == "" {
		m.contentMissing = true
		return m, nil
	}
	m.content = inRow
	m.notLossless = !utf8.ValidString(inRow)
	return m, nil
}

// 历史正文与当前设置一起备份；文件缺失时只接受非空的旧行内正文。
// 不调用仓储的读取接口，避免触发迁移或回写磁盘。
func (d *Dao) loadLegacySettingHistory(db *gorm.DB, m *legacySettingMatch) error {
	if err := db.Where("setting_id = ?", m.row.ID).Order("id").Find(&m.history).Error; err != nil {
		return err
	}
	for i := range m.history {
		h := &m.history[i]
		if h.VaultID != m.row.VaultID {
			return fmt.Errorf("history %d belongs to a different vault", h.ID)
		}
		body, exists, err := d.LoadContentFromFile(d.GetSettingHistoryFolderPath(m.row.UID, h.ID), "content.txt")
		if err != nil {
			return err
		}
		if exists {
			h.Content = body
		} else if h.Content == "" {
			m.contentMissing = true
			return nil
		}
		if !utf8.ValidString(h.Content) {
			m.notLossless = true
			return nil
		}
	}
	return nil
}

// deletedLegacyMatches returns the matched rows that were actually deleted.
// deletedLegacyMatches 返回真正被删除的命中行。
func deletedLegacyMatches(matches []legacySettingMatch, skipped map[int64]bool) []legacySettingMatch {
	out := make([]legacySettingMatch, 0, len(matches))
	for _, m := range matches {
		if !skipped[m.row.ID] {
			out = append(out, m)
		}
	}
	return out
}

// listCleanupUserUIDs reads live user ids straight from the user table without the
// repository's once-init path, so a dry-run never triggers AutoMigrate.
// listCleanupUserUIDs 直接从 user 表读取存活用户 id，不走仓储的 once-init 路径，
// 因此 dry-run 绝不触发 AutoMigrate。
func (d *Dao) listCleanupUserUIDs() ([]int64, error) {
	table := model.TableNameUser
	if !d.Db.Migrator().HasTable(table) {
		return nil, fmt.Errorf("user table %q not found; run the service once before cleanup", table)
	}
	var uids []int64
	if err := d.Db.Table(table).Where("is_deleted = ?", 0).Order("uid").Pluck("uid", &uids).Error; err != nil {
		return nil, fmt.Errorf("list users: %w", err)
	}
	return uids, nil
}

// lookupCleanupVaultID resolves a vault name on the tenant's own vault table
// without going through the repository, so no migration is triggered.
// lookupCleanupVaultID 在租户自己的 vault 表上解析库名，不经仓储，因此不触发迁移。
func (d *Dao) lookupCleanupVaultID(ctx context.Context, uid int64, name string) (int64, bool, error) {
	vdb, err := d.cleanupDB("user_vault_" + strconv.FormatInt(uid, 10))
	if err != nil || vdb == nil {
		return 0, false, err
	}
	table := model.TableNameVault
	if !vdb.Migrator().HasTable(table) {
		return 0, false, nil
	}
	var ids []int64
	if err := vdb.WithContext(ctx).Table(table).Where("vault = ? AND is_deleted = ?", name, 0).Limit(1).Pluck("id", &ids).Error; err != nil {
		return 0, false, err
	}
	if len(ids) == 0 {
		return 0, false, nil
	}
	return ids[0], true, nil
}

// backupPathOutsideContentTree rejects a backup path that would sit inside the
// storage/vault tree whose per-setting folders deletion removes. Both sides are
// resolved with EvalSymlinks so a symlinked parent cannot smuggle the backup
// under the content root. A backup path whose existing ancestors cannot be
// resolved is rejected as well.
// backupPathOutsideContentTree 拒绝落在 storage/vault 树内的备份路径，删除会移除该
// 树下的逐配置目录。两侧都用 EvalSymlinks 解析，防止经软链父目录把备份藏进内容根。
// 现有祖先无法解析的备份路径同样拒绝。
func backupPathOutsideContentTree(backupPath string) error {
	abs, err := filepath.Abs(backupPath)
	if err != nil {
		return fmt.Errorf("resolve backup path: %w", err)
	}
	// 备份文件本身可能尚不存在；逐级向上找到第一个存在的祖先并解析软链。
	// The backup file may not exist yet; walk up to the first existing ancestor
	// and resolve symlinks from there.
	resolved := abs
	probe := abs
	for {
		if real, err := filepath.EvalSymlinks(probe); err == nil {
			rel, relErr := filepath.Rel(probe, abs)
			if relErr != nil || strings.HasPrefix(rel, "..") {
				return fmt.Errorf("backup path %q escapes its resolved ancestor", backupPath)
			}
			resolved = filepath.Join(real, rel)
			break
		}
		parent := filepath.Dir(probe)
		if parent == probe {
			return fmt.Errorf("resolve backup path %q: %w", backupPath, err)
		}
		probe = parent
	}
	contentRoot, err := filepath.EvalSymlinks(filepath.Join("storage", "vault"))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("resolve content root: %w", err)
	}
	contentRoot, err = filepath.Abs(contentRoot)
	if err != nil {
		return fmt.Errorf("resolve content root: %w", err)
	}
	if resolved == contentRoot || strings.HasPrefix(resolved, contentRoot+string(os.PathSeparator)) {
		return fmt.Errorf("backup path %q is inside the content tree %q that cleanup removes; choose a location outside storage/vault", backupPath, contentRoot)
	}
	// 最近存在的祖先必须是目录，否则 OpenFile/MkdirAll 会把它当目录处理。
	// The nearest existing ancestor must be a directory, or OpenFile/MkdirAll
	// would try to treat it as one.
	if info, err := os.Stat(probe); err == nil && !info.IsDir() {
		return fmt.Errorf("backup path %q has a non-directory ancestor %q", backupPath, probe)
	}
	return nil
}

// writeLegacySettingBackup writes every matched row, including content, to a new
// 0600 file opened with O_EXCL. On any failure the partial file is removed so a
// retry cannot be blocked by a stale half-written backup.
// writeLegacySettingBackup 把全部命中行（含正文）写入以 O_EXCL 新建的 0600 文件。
// 任一步失败都会删除半成品文件，避免重试被残留的半截备份挡住。
func writeLegacySettingBackup(path string, uids []int64, matchesByUID map[int64][]legacySettingMatch) error {
	if _, err := os.Stat(path); err == nil {
		return fmt.Errorf("backup file already exists: %s", path)
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("check backup path: %w", err)
	}
	if dir := filepath.Dir(path); dir != "" {
		if err := os.MkdirAll(dir, 0755); err != nil {
			return fmt.Errorf("prepare backup directory: %w", err)
		}
	}
	backup, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
	if err != nil {
		return fmt.Errorf("create backup file: %w", err)
	}
	fail := func(err error) error {
		_ = backup.Close()
		_ = os.Remove(path)
		return err
	}
	writer := bufio.NewWriter(backup)
	for _, uid := range uids {
		for _, m := range matchesByUID[uid] {
			if m.contentMissing || m.notLossless {
				continue // 无法恢复的行不能伪装成空正文备份。
			}
			record := legacySettingBackupRecord{LegacySettingCleanupRow: m.row, Content: m.content}
			for i := range m.history {
				h := &m.history[i]
				record.History = append(record.History, legacyHistoryBackup{SettingHistory: *h, CreatedAt: &h.CreatedAt, UpdatedAt: &h.UpdatedAt})
			}
			line, err := json.Marshal(record)
			if err != nil {
				return fail(fmt.Errorf("encode backup row: %w", err))
			}
			if _, err := writer.Write(append(line, '\n')); err != nil {
				return fail(fmt.Errorf("write backup row: %w", err))
			}
		}
	}
	if err := writer.Flush(); err != nil {
		return fail(fmt.Errorf("flush backup: %w", err))
	}
	if err := backup.Sync(); err != nil {
		return fail(fmt.Errorf("sync backup: %w", err))
	}
	if err := backup.Close(); err != nil {
		_ = os.Remove(path)
		return fmt.Errorf("close backup: %w", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		_ = os.Remove(path)
		return fmt.Errorf("verify backup: %w", err)
	}
	if info.Mode().Perm() != 0600 {
		_ = os.Remove(path)
		return fmt.Errorf("backup file has unexpected mode %v, removed", info.Mode().Perm())
	}
	return nil
}

// deleteLegacySettingRows removes the scanned rows for one user in a single
// transaction. Each row is deleted only if its revision token (fallback:
// updated_timestamp for pre-revision rows) still equals the value seen during the
// scan, so two updates landing in the same millisecond are still told apart. Rows
// that changed in between are skipped and the transaction still commits for the
// unchanged ones. Rows whose content could not be backed up losslessly are never
// deleted.
// deleteLegacySettingRows 在单个事务里删除一个用户扫描到的行。每行只有在版本令牌
// （无令牌的旧行回退到 updated_timestamp）仍等于扫描值时才删除，因此同一毫秒内的
// 两次更新也能区分。期间被改动的行跳过，未改动的行照常提交。正文无法无损备份的行
// 绝不删除。
func (d *Dao) deleteLegacySettingRows(ctx context.Context, uid int64, matches []legacySettingMatch) (deleted int, skipped map[int64]bool, err error) {
	skipped = make(map[int64]bool)
	targets := make([]legacySettingMatch, 0, len(matches))
	for _, m := range matches {
		if m.contentMissing || m.notLossless {
			skipped[m.row.ID] = true
			continue
		}
		targets = append(targets, m)
	}
	if len(targets) == 0 {
		return 0, skipped, nil
	}
	db := d.ResolveDB("user_setting_" + strconv.FormatInt(uid, 10))
	if db == nil {
		return 0, skipped, fmt.Errorf("setting database unavailable for uid %d", uid)
	}
	table := model.TableNameSetting
	hasHistory := db.Migrator().HasTable(model.TableNameSettingHistory)
	err = db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		for _, m := range targets {
			row := m.row
			q := tx.Table(table).Where("id = ? AND vault_id = ?", row.ID, row.VaultID)
			if row.Revision != "" {
				q = q.Where("revision = ?", row.Revision)
			} else {
				q = q.Where("updated_timestamp = ? AND (revision = ? OR revision IS NULL)", row.UpdatedTimestamp, "")
			}
			res := q.Delete(&model.Setting{})
			if res.Error != nil {
				return res.Error
			}
			if res.RowsAffected != 1 {
				skipped[row.ID] = true
				continue
			}
			// 只删除已经备份的版本。历史被迁移、替换或新增时回滚整个用户的事务。
			for _, h := range m.history {
				res := tx.Where("id = ? AND setting_id = ? AND vault_id = ? AND version = ? AND content_hash = ?",
					h.ID, row.ID, row.VaultID, h.Version, h.ContentHash).Delete(&model.SettingHistory{})
				if res.Error != nil {
					return res.Error
				}
				if res.RowsAffected != 1 {
					return fmt.Errorf("history %d changed since backup", h.ID)
				}
			}
			if hasHistory {
				var remaining int64
				if err := tx.Model(&model.SettingHistory{}).Where("setting_id = ?", row.ID).Count(&remaining).Error; err != nil {
					return err
				}
				if remaining != 0 {
					return fmt.Errorf("history of setting %d changed since backup", row.ID)
				}
			}
			deleted++
		}
		return nil
	})
	if err != nil {
		return 0, skipped, fmt.Errorf("delete settings for uid %d: %w", uid, err)
	}
	return deleted, skipped, nil
}
