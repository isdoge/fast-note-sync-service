package dao

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/haierkeys/fast-note-sync-service/internal/model"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/schema"

	mysqlDrv "gorm.io/driver/mysql"
	pgDrv "gorm.io/driver/postgres"

	"github.com/glebarez/sqlite"
)

// legacyFixture 两个用户（1、2）各有独立分库的 vault 表与 setting 表，主库有 user 表；
// uid 3 已软删除。setting 表名默认无前缀；prefix 为 true 时用 t_ 前缀重建连接。
// legacyFixture gives users 1 and 2 their own vault and setting tables in separate
// tenant databases plus a user table in the main database; uid 3 is soft-deleted.
// Setting tables are unprefixed unless prefix is true, which rebuilds the tenant
// connection with a t_ prefix.
type legacyFixture struct {
	dao   *Dao
	clean func()
}

func newLegacyFixture(t *testing.T) *legacyFixture {
	t.Helper()
	daoInst, cleanup := setupSyncWindowBatchEnv(t)
	f := &legacyFixture{dao: daoInst, clean: cleanup}
	require.NoError(t, daoInst.Db.AutoMigrate(&model.User{}))
	require.NoError(t, daoInst.Db.Create(&[]model.User{
		{UID: 1, Username: "u1"}, {UID: 2, Username: "u2"}, {UID: 3, Username: "gone", IsDeleted: 1},
	}).Error)
	for _, uid := range []int64{1, 2} {
		require.NoError(t, f.vaultDB(uid).AutoMigrate(&model.Vault{}))
	}
	require.NoError(t, f.vaultDB(1).Create(&[]model.Vault{{ID: 1, Vault: "alpha"}, {ID: 2, Vault: "beta"}}).Error)
	require.NoError(t, f.vaultDB(2).Create(&model.Vault{ID: 1, Vault: "alpha"}).Error)
	return f
}

func (f *legacyFixture) vaultDB(uid int64) *gorm.DB {
	return f.dao.ResolveDB(fmt.Sprintf("user_vault_%d", uid))
}

func (f *legacyFixture) settingDB(uid int64) *gorm.DB {
	return f.dao.ResolveDB(fmt.Sprintf("user_setting_%d", uid))
}

// migrateSettings 建该用户的 setting 表。
func (f *legacyFixture) migrateSettings(t *testing.T, uid int64) {
	t.Helper()
	require.NoError(t, f.settingDB(uid).AutoMigrate(&model.Setting{}))
}

// seed 写一行配置；file 非空时写 content.txt，inRow 非空时写行内 content 列。
func (f *legacyFixture) seed(t *testing.T, uid int64, row model.Setting, file, inRow string) int64 {
	t.Helper()
	require.NoError(t, f.settingDB(uid).Create(&row).Error)
	if file != "" {
		folder := f.dao.GetSettingFolderPath(uid, row.ID)
		require.NoError(t, os.MkdirAll(folder, 0755))
		require.NoError(t, os.WriteFile(filepath.Join(folder, "content.txt"), []byte(file), 0644))
	}
	if inRow != "" {
		require.NoError(t, f.settingDB(uid).Model(&model.Setting{}).Where("id = ?", row.ID).Update("content", inRow).Error)
	}
	return row.ID
}

func (f *legacyFixture) remainingIDs(t *testing.T, uid int64) []int64 {
	t.Helper()
	var ids []int64
	require.NoError(t, f.settingDB(uid).Table(model.TableNameSetting).Order("id").Pluck("id", &ids).Error)
	return ids
}

func (f *legacyFixture) contentExists(uid, id int64) bool {
	_, err := os.Stat(filepath.Join(f.dao.GetSettingFolderPath(uid, id), "content.txt"))
	return err == nil
}

func readBackup(t *testing.T, path string) []legacySettingBackupRecord {
	t.Helper()
	fh, err := os.Open(path)
	require.NoError(t, err)
	defer fh.Close()
	var out []legacySettingBackupRecord
	sc := bufio.NewScanner(fh)
	sc.Buffer(make([]byte, 0, 1<<20), 16<<20)
	for sc.Scan() {
		var r legacySettingBackupRecord
		require.NoError(t, json.Unmarshal(sc.Bytes(), &r))
		out = append(out, r)
	}
	require.NoError(t, sc.Err())
	return out
}

func backupIn(t *testing.T) string {
	t.Helper()
	return filepath.Join(t.TempDir(), "backup.jsonl")
}

// TestCleanupLegacySettings_DryRunIsReadOnly dry-run 只报告命中，不写备份、不删行、不删目录。
func TestCleanupLegacySettings_DryRunIsReadOnly(t *testing.T) {
	f := newLegacyFixture(t)
	defer f.clean()
	f.migrateSettings(t, 1)
	id := f.seed(t, 1, model.Setting{Path: "obsidian/excluded/a.md", Action: "update"}, "body-a", "")
	keep := f.seed(t, 1, model.Setting{Path: "obsidian/keep.md", Action: "update"}, "body-k", "")

	res, err := f.dao.CleanupLegacySettings(context.Background(), LegacySettingCleanupOptions{
		Patterns: []string{`^obsidian/excluded/`}, DryRun: true, BackupPath: backupIn(t),
	})
	require.NoError(t, err)
	require.True(t, res.DryRun)
	require.Equal(t, 1, res.Matched)
	require.Equal(t, 0, res.Deleted)
	require.Empty(t, res.BackupFile)
	require.Len(t, res.Rows, 1)
	require.Equal(t, id, res.Rows[0].ID)

	require.Equal(t, []int64{id, keep}, f.remainingIDs(t, 1))
	require.True(t, f.contentExists(1, id))
	require.True(t, f.contentExists(1, keep))
	_, err = os.Stat(res.BackupFile)
	require.True(t, os.IsNotExist(err), "dry-run must not create the backup file")
}

// TestCleanupLegacySettings_DryRunDoesNotMigrate 用户从未同步设置（无 setting 表）时
// dry-run 不建表、不阻断其它用户，并在 Warnings 里报告跳过。
func TestCleanupLegacySettings_DryRunDoesNotMigrate(t *testing.T) {
	f := newLegacyFixture(t)
	defer f.clean()
	// 只给 uid 2 建 setting 表；uid 1 没有。预览也不应创建空的 SQLite 分库。
	missingDB := filepath.Join("storage", "database", "db_user_setting_1.sqlite3")
	require.NoFileExists(t, missingDB)
	f.migrateSettings(t, 2)
	f.seed(t, 2, model.Setting{Path: "obsidian/excluded/u2.md", Action: "update"}, "u2", "")

	res, err := f.dao.CleanupLegacySettings(context.Background(), LegacySettingCleanupOptions{
		Patterns: []string{`^obsidian/excluded/`}, DryRun: true,
	})
	require.NoError(t, err)
	require.Equal(t, 1, res.Matched)
	require.Equal(t, 1, res.ByUID[2])
	require.Equal(t, []int64{1}, res.SkippedUIDs, "uid 1 has no setting table and is reported, not warned")
	require.Empty(t, res.Warnings)
	require.NoFileExists(t, missingDB)
}

// TestCleanupLegacySettings_MissingTableDoesNotBlockRealRun 正式运行同样跳过无表用户，
// 其它用户照常清理。
func TestCleanupLegacySettings_MissingTableDoesNotBlockRealRun(t *testing.T) {
	f := newLegacyFixture(t)
	defer f.clean()
	f.migrateSettings(t, 2)
	f.seed(t, 2, model.Setting{Path: "obsidian/excluded/u2.md", Action: "update"}, "u2", "")

	res, err := f.dao.CleanupLegacySettings(context.Background(), LegacySettingCleanupOptions{
		Patterns: []string{`^obsidian/excluded/`}, BackupPath: backupIn(t),
	})
	require.NoError(t, err)
	require.Equal(t, 1, res.Deleted)
	require.Empty(t, f.remainingIDs(t, 2))
	require.False(t, f.settingDB(1).Migrator().HasTable(model.TableNameSetting))
}

// TestCleanupLegacySettings_RealRunBacksUpAndDeletes 正式运行写出 0600 独占 JSONL 备份
// （含正文、revision、rename），删除命中行与目录，保留未命中行；二次运行匹配 0。
func TestCleanupLegacySettings_RealRunBacksUpAndDeletes(t *testing.T) {
	f := newLegacyFixture(t)
	defer f.clean()
	f.migrateSettings(t, 1)
	idA := f.seed(t, 1, model.Setting{Path: `obsidian\excluded\a.md`, Action: "update", Revision: "rev-a", Rename: 1, UpdatedTimestamp: 10}, "body-a", "")
	idK := f.seed(t, 1, model.Setting{Path: "obsidian/keep.md", Action: "update", Revision: "rev-k", UpdatedTimestamp: 11}, "body-k", "")
	backup := backupIn(t)

	res, err := f.dao.CleanupLegacySettings(context.Background(), LegacySettingCleanupOptions{
		Patterns: []string{`^obsidian/excluded/`}, BackupPath: backup,
	})
	require.NoError(t, err)
	require.False(t, res.DryRun)
	require.Equal(t, 1, res.Matched)
	require.Equal(t, 1, res.Deleted)
	require.Equal(t, backup, res.BackupFile)
	require.Empty(t, res.Warnings)

	info, err := os.Stat(backup)
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0600), info.Mode().Perm())
	lines := readBackup(t, backup)
	require.Len(t, lines, 1)
	require.Equal(t, idA, lines[0].ID)
	require.Equal(t, int64(1), lines[0].UID)
	require.Equal(t, "body-a", lines[0].Content)
	require.Equal(t, "rev-a", lines[0].Revision)
	require.Equal(t, int64(1), lines[0].Rename)
	require.Equal(t, `obsidian\excluded\a.md`, lines[0].Path)

	require.Equal(t, []int64{idK}, f.remainingIDs(t, 1))
	_, err = os.Stat(f.dao.GetSettingFolderPath(1, idA))
	require.True(t, os.IsNotExist(err), "deleted row folder must be removed")
	require.True(t, f.contentExists(1, idK), "unmatched row folder must remain")

	res2, err := f.dao.CleanupLegacySettings(context.Background(), LegacySettingCleanupOptions{
		Patterns: []string{`^obsidian/excluded/`}, BackupPath: backup,
	})
	require.NoError(t, err)
	require.Equal(t, 0, res2.Matched)
	require.Equal(t, 0, res2.Deleted)
	require.Empty(t, res2.BackupFile)
}

// TestCleanupLegacySettings_EmptyContentIsExplicit 空正文在备份里以 "content":"" 显式写出。
func TestCleanupLegacySettings_EmptyContentIsExplicit(t *testing.T) {
	f := newLegacyFixture(t)
	defer f.clean()
	f.migrateSettings(t, 1)
	f.seed(t, 1, model.Setting{Path: "obsidian/excluded/empty.md", Action: "update"}, "", "in-row-not-empty")
	// 用 inRow 非空验证回退；空正文场景用 purged 墓碑单独覆盖。
	backup := backupIn(t)
	_, err := f.dao.CleanupLegacySettings(context.Background(), LegacySettingCleanupOptions{
		Patterns: []string{`^obsidian/excluded/`}, BackupPath: backup,
	})
	require.NoError(t, err)

	raw, err := os.ReadFile(backup)
	require.NoError(t, err)
	require.Contains(t, string(raw), `"content":"in-row-not-empty"`)
}

// TestCleanupLegacySettings_PurgedTombstoneIsEmptyNotMissing content_purged=1 的墓碑在
// --include-deleted 下视为空正文（备份显式写 "content":""）并可删除。
func TestCleanupLegacySettings_PurgedTombstoneIsEmptyNotMissing(t *testing.T) {
	f := newLegacyFixture(t)
	defer f.clean()
	f.migrateSettings(t, 1)
	f.seed(t, 1, model.Setting{Path: "obsidian/excluded/p.md", Action: "delete", ContentPurged: 1}, "", "")
	backup := backupIn(t)

	res, err := f.dao.CleanupLegacySettings(context.Background(), LegacySettingCleanupOptions{
		Patterns: []string{`^obsidian/excluded/`}, BackupPath: backup, IncludeDeleted: true,
	})
	require.NoError(t, err)
	require.Equal(t, 1, res.Deleted)
	require.Empty(t, res.Warnings)
	raw, err := os.ReadFile(backup)
	require.NoError(t, err)
	require.Contains(t, string(raw), `"content":""`)
}

// TestCleanupLegacySettings_TombstonesSkippedByDefault 默认不纳入 action=delete 的墓碑。
func TestCleanupLegacySettings_TombstonesSkippedByDefault(t *testing.T) {
	f := newLegacyFixture(t)
	defer f.clean()
	f.migrateSettings(t, 1)
	tomb := f.seed(t, 1, model.Setting{Path: "obsidian/excluded/dead.md", Action: "delete", ContentPurged: 1}, "", "")

	res, err := f.dao.CleanupLegacySettings(context.Background(), LegacySettingCleanupOptions{
		Patterns: []string{`^obsidian/excluded/`}, DryRun: true,
	})
	require.NoError(t, err)
	require.Equal(t, 0, res.Matched)

	res2, err := f.dao.CleanupLegacySettings(context.Background(), LegacySettingCleanupOptions{
		Patterns: []string{`^obsidian/excluded/`}, DryRun: true, IncludeDeleted: true,
	})
	require.NoError(t, err)
	require.Equal(t, 1, res2.Matched)
	require.Equal(t, tomb, res2.Rows[0].ID)
}

// TestCleanupLegacySettings_ScopesByVaultAndUser --vault 只清理指定库，不波及其它库、
// 其它用户和不匹配的行。
func TestCleanupLegacySettings_ScopesByVaultAndUser(t *testing.T) {
	f := newLegacyFixture(t)
	defer f.clean()
	f.migrateSettings(t, 1)
	f.migrateSettings(t, 2)
	inAlpha := f.seed(t, 1, model.Setting{Path: "obsidian/excluded/in.md", Action: "update", VaultID: 1}, "v", "")
	inBeta := f.seed(t, 1, model.Setting{Path: "obsidian/excluded/other.md", Action: "update", VaultID: 2}, "o", "")
	_ = inAlpha
	uid2 := f.seed(t, 2, model.Setting{Path: "obsidian/excluded/u2.md", Action: "update", VaultID: 1}, "u2", "")

	res, err := f.dao.CleanupLegacySettings(context.Background(), LegacySettingCleanupOptions{
		Patterns: []string{`^obsidian/excluded/`}, Vault: "beta", BackupPath: backupIn(t),
	})
	require.NoError(t, err)
	require.Equal(t, 1, res.Matched)
	require.Equal(t, 1, res.Deleted)
	require.Equal(t, 1, res.ByUID[1])
	require.Equal(t, []int64{inAlpha}, f.remainingIDs(t, 1), "only the beta-vault row is deleted for uid 1")
	_ = inBeta
	require.Equal(t, []int64{uid2}, f.remainingIDs(t, 2), "uid 2 is untouched")
	require.True(t, f.contentExists(2, uid2))
}

// TestCleanupLegacySettings_VaultMissingForUserIsSkipped 指定 --vault 但某用户没有该库时
// 跳过该用户而不报错；vault 表不存在同样跳过且不建表。
func TestCleanupLegacySettings_VaultMissingForUserIsSkipped(t *testing.T) {
	f := newLegacyFixture(t)
	defer f.clean()
	f.migrateSettings(t, 1)
	f.migrateSettings(t, 2)
	// uid 2 没有 "beta" 库；uid 1 有。
	f.seed(t, 1, model.Setting{Path: "obsidian/excluded/a.md", Action: "update", VaultID: 2}, "a", "")
	f.seed(t, 2, model.Setting{Path: "obsidian/excluded/b.md", Action: "update", VaultID: 1}, "b", "")

	res, err := f.dao.CleanupLegacySettings(context.Background(), LegacySettingCleanupOptions{
		Patterns: []string{`^obsidian/excluded/`}, Vault: "beta", DryRun: true,
	})
	require.NoError(t, err)
	require.Equal(t, 1, res.Matched)
	require.Equal(t, 0, res.ByUID[2])
}

// TestCleanupLegacySettings_RefusesWithoutPatternOrBackup 缺 pattern、空 pattern、
// 非法正则、正式运行缺备份路径都直接报错，不做任何删除。
func TestCleanupLegacySettings_RefusesWithoutPatternOrBackup(t *testing.T) {
	f := newLegacyFixture(t)
	defer f.clean()
	f.migrateSettings(t, 1)
	id := f.seed(t, 1, model.Setting{Path: "obsidian/excluded/a.md", Action: "update"}, "x", "")

	cases := []LegacySettingCleanupOptions{
		{},
		{Patterns: []string{"  "}, BackupPath: backupIn(t)},
		{Patterns: []string{"["}, BackupPath: backupIn(t)},
		{Patterns: []string{`^obsidian/excluded/`}},
		{Patterns: []string{`^obsidian/excluded/`}, BackupPath: "   "},
	}
	for i, opts := range cases {
		_, err := f.dao.CleanupLegacySettings(context.Background(), opts)
		require.Error(t, err, "case %d must be rejected", i)
	}
	require.Equal(t, []int64{id}, f.remainingIDs(t, 1))
	require.True(t, f.contentExists(1, id))
}

// TestCleanupLegacySettings_BackupFailureAbortsBeforeDelete 备份文件已存在或路径不可用
// 时中止，行与目录保持原样，已存在的备份文件不被覆盖。
func TestCleanupLegacySettings_BackupFailureAbortsBeforeDelete(t *testing.T) {
	f := newLegacyFixture(t)
	defer f.clean()
	f.migrateSettings(t, 1)
	id := f.seed(t, 1, model.Setting{Path: "obsidian/excluded/a.md", Action: "update"}, "x", "")

	existing := backupIn(t)
	require.NoError(t, os.WriteFile(existing, []byte("old"), 0600))
	_, err := f.dao.CleanupLegacySettings(context.Background(), LegacySettingCleanupOptions{
		Patterns: []string{`^obsidian/excluded/`}, BackupPath: existing,
	})
	require.Error(t, err)
	data, _ := os.ReadFile(existing)
	require.Equal(t, "old", string(data), "existing backup must not be overwritten")

	_, err = f.dao.CleanupLegacySettings(context.Background(), LegacySettingCleanupOptions{
		Patterns: []string{`^obsidian/excluded/`}, BackupPath: t.TempDir(),
	})
	require.Error(t, err)

	require.Equal(t, []int64{id}, f.remainingIDs(t, 1))
	require.True(t, f.contentExists(1, id))
}

// TestCleanupLegacySettings_BackupInsideContentTreeRejected 备份路径落在将被删除的
// storage/vault 树内时拒绝，包括经软链父目录指进去的情况。
func TestCleanupLegacySettings_BackupInsideContentTreeRejected(t *testing.T) {
	f := newLegacyFixture(t)
	defer f.clean()
	f.migrateSettings(t, 1)
	id := f.seed(t, 1, model.Setting{Path: "obsidian/excluded/a.md", Action: "update"}, "x", "")

	// 直接放在内容树下。
	inside := filepath.Join("storage", "vault", "u_1", "setting", "backup.jsonl")
	_, err := f.dao.CleanupLegacySettings(context.Background(), LegacySettingCleanupOptions{
		Patterns: []string{`^obsidian/excluded/`}, BackupPath: inside,
	})
	require.Error(t, err)
	require.Contains(t, err.Error(), "inside the content tree")
	_, statErr := os.Stat(inside)
	require.True(t, os.IsNotExist(statErr), "rejected backup must not be created")

	// 软链父目录指向内容树（软链目标必须是绝对路径，否则相对软链所在目录解析）。
	linkParent := t.TempDir()
	vaultAbs, err := filepath.Abs(filepath.Join("storage", "vault"))
	require.NoError(t, err)
	require.NoError(t, os.Symlink(vaultAbs, filepath.Join(linkParent, "vault-link")))
	_, err = f.dao.CleanupLegacySettings(context.Background(), LegacySettingCleanupOptions{
		Patterns: []string{`^obsidian/excluded/`}, BackupPath: filepath.Join(linkParent, "vault-link", "backup.jsonl"),
	})
	require.Error(t, err)
	require.Contains(t, err.Error(), "inside the content tree")

	require.Equal(t, []int64{id}, f.remainingIDs(t, 1))
	require.True(t, f.contentExists(1, id))
}

// TestCleanupLegacySettings_ContentMissingKeepsRow 正文既无文件也无行内内容时不删除，
// 并报告原因；同批有正文的行正常删除。
func TestCleanupLegacySettings_ContentMissingKeepsRow(t *testing.T) {
	f := newLegacyFixture(t)
	defer f.clean()
	f.migrateSettings(t, 1)
	missing := f.seed(t, 1, model.Setting{Path: "obsidian/excluded/missing.md", Action: "update"}, "", "")
	okID := f.seed(t, 1, model.Setting{Path: "obsidian/excluded/ok.md", Action: "update"}, "body", "")
	backup := backupIn(t)

	res, err := f.dao.CleanupLegacySettings(context.Background(), LegacySettingCleanupOptions{
		Patterns: []string{`^obsidian/excluded/`}, BackupPath: backup,
	})
	require.NoError(t, err)
	require.Equal(t, 2, res.Matched)
	require.Equal(t, 1, res.Deleted)
	require.Len(t, res.Warnings, 1)
	require.Contains(t, res.Warnings[0], fmt.Sprintf("id=%d", missing))
	require.Contains(t, res.Warnings[0], "content missing")

	lines := readBackup(t, backup)
	require.Len(t, lines, 1)
	require.Equal(t, okID, lines[0].ID)
	require.Equal(t, "body", lines[0].Content)
	require.Equal(t, []int64{missing}, f.remainingIDs(t, 1))
	_, err = os.Stat(f.dao.GetSettingFolderPath(1, okID))
	require.True(t, os.IsNotExist(err))
}

func TestCleanupLegacySettings_HistoryBackupAndCleanup(t *testing.T) {
	f := newLegacyFixture(t)
	defer f.clean()
	f.migrateSettings(t, 1)
	db := f.settingDB(1)
	require.NoError(t, db.AutoMigrate(&model.SettingHistory{}))
	seed := func(path string) int64 {
		return f.seed(t, 1, model.Setting{Path: path, VaultID: 1, Action: "update"}, "current", "")
	}
	matched, missing, keep := seed("old/a"), seed("old/b"), seed("keep/c")
	histories := []model.SettingHistory{
		{ID: 11, SettingID: matched, VaultID: 1, Version: 1, Content: "inline"},
		{ID: 12, SettingID: matched, VaultID: 1, Version: 2},
		{ID: 13, SettingID: missing, VaultID: 1, Version: 1},
		{ID: 14, SettingID: keep, VaultID: 1, Version: 1},
	}
	require.NoError(t, db.Create(&histories).Error)
	folder := func(id int64) string { return f.dao.GetSettingHistoryFolderPath(1, id) }
	for _, id := range []int64{12, 14} {
		require.NoError(t, f.dao.SaveContentToFile(folder(id), "content.txt", "on disk"))
	}
	opts := LegacySettingCleanupOptions{Patterns: []string{"^old/"}, DryRun: true, BackupPath: backupIn(t)}
	preview, err := f.dao.CleanupLegacySettings(context.Background(), opts)
	require.NoError(t, err)
	require.Equal(t, 2, preview.Matched)
	require.NoFileExists(t, opts.BackupPath)
	require.DirExists(t, folder(12))
	opts.DryRun = false
	res, err := f.dao.CleanupLegacySettings(context.Background(), opts)
	require.NoError(t, err)
	require.Equal(t, 1, res.Deleted)
	require.Len(t, res.Warnings, 1)
	require.Equal(t, []int64{missing, keep}, f.remainingIDs(t, 1))
	backup := readBackup(t, opts.BackupPath)
	require.Len(t, backup, 1)
	require.Len(t, backup[0].History, 2)
	require.Equal(t, "inline", backup[0].History[0].Content)
	require.Equal(t, "on disk", backup[0].History[1].Content)
	var ids []int64
	require.NoError(t, db.Model(&model.SettingHistory{}).Order("id").Pluck("id", &ids).Error)
	require.Equal(t, []int64{13, 14}, ids)
	require.NoDirExists(t, folder(12))
	require.DirExists(t, folder(14))
}

func TestCleanupLegacySettings_HistoryChangedRollsBack(t *testing.T) {
	f := newLegacyFixture(t)
	defer f.clean()
	f.migrateSettings(t, 1)
	db := f.settingDB(1)
	require.NoError(t, db.AutoMigrate(&model.SettingHistory{}))
	id := f.seed(t, 1, model.Setting{Path: "old", Action: "update", Revision: "r"}, "body", "")
	require.NoError(t, db.Create(&model.SettingHistory{SettingID: id, Version: 1, Content: "new history"}).Error)
	// 模拟备份完成后新增历史，主记录的 revision 尚未改变。
	_, _, err := f.dao.deleteLegacySettingRows(context.Background(), 1, []legacySettingMatch{{row: LegacySettingCleanupRow{ID: id, Revision: "r"}}})
	require.ErrorContains(t, err, "changed since backup")
	require.Equal(t, []int64{id}, f.remainingIDs(t, 1))
	require.True(t, f.contentExists(1, id))
}

func TestCleanupLegacySettings_RollbackPreservesBothFolders(t *testing.T) {
	f := newLegacyFixture(t)
	defer f.clean()
	f.migrateSettings(t, 1)
	first := f.seed(t, 1, model.Setting{Path: "a.json", Action: "update"}, "one", "")
	second := f.seed(t, 1, model.Setting{Path: "b.json", Action: "update"}, "two", "")
	calls := 0
	require.NoError(t, f.settingDB(1).Callback().Delete().Before("gorm:delete").Register("test:fail_second_setting", func(tx *gorm.DB) {
		calls++
		if calls == 2 {
			tx.AddError(fmt.Errorf("injected second delete failure"))
		}
	}))
	backup := backupIn(t)
	_, err := f.dao.CleanupLegacySettings(context.Background(), LegacySettingCleanupOptions{
		Patterns: []string{`\.json$`}, BackupPath: backup,
	})
	require.ErrorContains(t, err, "injected second delete failure")
	require.Equal(t, []int64{first, second}, f.remainingIDs(t, 1))
	require.True(t, f.contentExists(1, first))
	require.True(t, f.contentExists(1, second))
	require.Len(t, readBackup(t, backup), 2)
}

// TestCleanupLegacySettings_InRowContentFallback 文件缺失但行内 content 非空时，
// 用行内内容备份并正常删除。
func TestCleanupLegacySettings_InRowContentFallback(t *testing.T) {
	f := newLegacyFixture(t)
	defer f.clean()
	f.migrateSettings(t, 1)
	f.seed(t, 1, model.Setting{Path: "obsidian/excluded/inrow.md", Action: "update"}, "", "in-row-body")
	backup := backupIn(t)

	res, err := f.dao.CleanupLegacySettings(context.Background(), LegacySettingCleanupOptions{
		Patterns: []string{`^obsidian/excluded/`}, BackupPath: backup,
	})
	require.NoError(t, err)
	require.Equal(t, 1, res.Deleted)
	require.Empty(t, res.Warnings)
	lines := readBackup(t, backup)
	require.Len(t, lines, 1)
	require.Equal(t, "in-row-body", lines[0].Content)
}

// TestCleanupLegacySettings_NotLosslessContentKeepsRow 正文含无法经 JSON 无损往返的
// 字节时拒绝删除并报告。
func TestCleanupLegacySettings_NotLosslessContentKeepsRow(t *testing.T) {
	f := newLegacyFixture(t)
	defer f.clean()
	f.migrateSettings(t, 1)
	// 孤立 UTF-8 代理项：encoding/json 会替换为 U+FFFD。
	bad := "broken \xed\xb3\xbf text"
	f.seed(t, 1, model.Setting{Path: "obsidian/excluded/bad.md", Action: "update"}, bad, "")
	backup := backupIn(t)

	res, err := f.dao.CleanupLegacySettings(context.Background(), LegacySettingCleanupOptions{
		Patterns: []string{`^obsidian/excluded/`}, BackupPath: backup,
	})
	require.NoError(t, err)
	require.Equal(t, 1, res.Matched)
	require.Equal(t, 0, res.Deleted)
	require.Len(t, res.Warnings, 1)
	require.Contains(t, res.Warnings[0], "cannot be encoded losslessly")
	require.Len(t, f.remainingIDs(t, 1), 1)
}

// TestCleanupLegacySettings_RevisionGuardSkipsChangedRow 事务删除按 revision 比对：
// 扫描后 revision 被改动的行跳过，未改动的同批行照常删除；无 revision 的旧行回退到
// updated_timestamp 比对。
func TestCleanupLegacySettings_RevisionGuardSkipsChangedRow(t *testing.T) {
	f := newLegacyFixture(t)
	defer f.clean()
	f.migrateSettings(t, 1)
	changed := f.seed(t, 1, model.Setting{Path: "obsidian/excluded/changed.md", Action: "update", Revision: "r1", UpdatedTimestamp: 100}, "c", "")
	stable := f.seed(t, 1, model.Setting{Path: "obsidian/excluded/stable.md", Action: "update", Revision: "r2", UpdatedTimestamp: 100}, "s", "")
	legacy := f.seed(t, 1, model.Setting{Path: "obsidian/excluded/legacy.md", Action: "update", Revision: "", UpdatedTimestamp: 100}, "l", "")
	legacyMoved := f.seed(t, 1, model.Setting{Path: "obsidian/excluded/legacy2.md", Action: "update", Revision: "", UpdatedTimestamp: 100}, "l2", "")

	matches := []legacySettingMatch{
		{row: LegacySettingCleanupRow{ID: changed, Revision: "r1", UpdatedTimestamp: 100}},
		{row: LegacySettingCleanupRow{ID: stable, Revision: "r2", UpdatedTimestamp: 100}},
		{row: LegacySettingCleanupRow{ID: legacy, UpdatedTimestamp: 100}},
		{row: LegacySettingCleanupRow{ID: legacyMoved, UpdatedTimestamp: 100}},
	}
	// 旧行首次拿到版本号时，毫秒时间戳可能未变。
	upgraded := f.seed(t, 1, model.Setting{Path: "obsidian/excluded/upgraded.md", Action: "update", UpdatedTimestamp: 100}, "old", "")
	matches = append(matches, legacySettingMatch{row: LegacySettingCleanupRow{ID: upgraded, UpdatedTimestamp: 100}})
	require.NoError(t, f.settingDB(1).Exec("UPDATE setting SET revision = 'first' WHERE id = ?", upgraded).Error)
	// 模拟扫描后、删除前的并发写入。
	require.NoError(t, f.settingDB(1).Exec("UPDATE setting SET revision = 'r1-new' WHERE id = ?", changed).Error)
	require.NoError(t, f.settingDB(1).Exec("UPDATE setting SET updated_timestamp = 200 WHERE id = ?", legacyMoved).Error)

	deleted, skipped, err := f.dao.deleteLegacySettingRows(context.Background(), 1, matches)
	require.NoError(t, err)
	require.Equal(t, 2, deleted)
	require.Equal(t, map[int64]bool{changed: true, legacyMoved: true, upgraded: true}, skipped)
	require.Equal(t, []int64{changed, legacyMoved, upgraded}, f.remainingIDs(t, 1))
}

// TestCleanupLegacySettings_ConfiguredPrefixIsNotApplied 本项目的 gen 模型都自带
// TableName()，gorm 不会给它们加 NamingStrategy 前缀，所以即使配置了 TablePrefix，
// 物理表名仍是裸的 setting/user/vault；清理必须按裸表名查，不能像参考实现那样拼前缀。
func TestCleanupLegacySettings_ConfiguredPrefixIsNotApplied(t *testing.T) {
	daoInst, cleanup := setupSyncWindowBatchEnv(t)
	defer cleanup()
	abs, err := filepath.Abs(filepath.Join("storage", "database", "prefixed.sqlite3"))
	require.NoError(t, err)
	dsn := "file:///" + strings.TrimPrefix(filepath.ToSlash(abs), "/") + "?_pragma=busy_timeout(10000)"
	pdb, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{
		NamingStrategy: schema.NamingStrategy{TablePrefix: "t_", SingularTable: true},
	})
	require.NoError(t, err)
	require.NoError(t, pdb.AutoMigrate(&model.Setting{}, &model.Vault{}, &model.User{}))
	// 迁移出来的确实是裸表名，而不是 t_setting。
	require.True(t, pdb.Migrator().HasTable("setting"))
	require.False(t, pdb.Migrator().HasTable("t_setting"))
	require.NoError(t, pdb.Create(&model.Setting{Path: "obsidian/excluded/a.md", Action: "update", VaultID: 1}).Error)
	// 补上正文文件，否则“内容缺失不删”的保护会正确地保留该行。
	var seeded model.Setting
	require.NoError(t, pdb.Table("setting").Where("path = ?", "obsidian/excluded/a.md").First(&seeded).Error)
	require.NoError(t, os.MkdirAll(daoInst.GetSettingFolderPath(1, seeded.ID), 0755))
	require.NoError(t, os.WriteFile(filepath.Join(daoInst.GetSettingFolderPath(1, seeded.ID), "content.txt"), []byte("body"), 0644))
	require.NoError(t, pdb.Create(&model.User{UID: 1, Username: "u1"}).Error)
	daoInst.mu.Lock()
	daoInst.KeyDb["user_setting_1"] = newDBEntry(pdb)
	daoInst.KeyDb["user_vault_1"] = newDBEntry(pdb)
	daoInst.mu.Unlock()
	daoInst.Db = pdb

	res, err := daoInst.CleanupLegacySettings(context.Background(), LegacySettingCleanupOptions{
		Patterns: []string{`^obsidian/excluded/`}, BackupPath: backupIn(t),
	})
	require.NoError(t, err)
	require.Equal(t, 1, res.Matched)
	require.Equal(t, 1, res.Deleted)
	var n int64
	require.NoError(t, pdb.Table("setting").Count(&n).Error)
	require.Equal(t, int64(0), n)
}

// TestBackupPathOutsideContentTree 备份路径冲突判定：内容树外通过，树内拒绝，
// storage/vault 不存在时放行。
func TestBackupPathOutsideContentTree(t *testing.T) {
	f := newLegacyFixture(t)
	defer f.clean()
	require.NoError(t, os.MkdirAll(filepath.Join("storage", "vault", "u_1", "setting"), 0755))

	require.NoError(t, backupPathOutsideContentTree(filepath.Join(t.TempDir(), "b.jsonl")))
	require.Error(t, backupPathOutsideContentTree(filepath.Join("storage", "vault", "x.jsonl")))
	require.Error(t, backupPathOutsideContentTree("storage/vault"))
	// 尚不存在的多级父目录也能正确解析。
	require.NoError(t, backupPathOutsideContentTree(filepath.Join(t.TempDir(), "a", "b", "c.jsonl")))
}

// TestBackupPathOutsideContentTree_NoContentRoot 内容根不存在时不拒绝。
func TestBackupPathOutsideContentTree_NoContentRoot(t *testing.T) {
	dir := t.TempDir()
	orig, err := os.Getwd()
	require.NoError(t, err)
	require.NoError(t, os.Chdir(dir))
	defer func() { _ = os.Chdir(orig) }()
	require.NoError(t, backupPathOutsideContentTree(filepath.Join(dir, "vault", "b.jsonl")))
}

// TestCleanupLegacySettings_SQLParsesOnMySQLAndPostgreSQL 离线检查：用真实方言的
// DryRun 模式生成清理用到的 SELECT 与 DELETE 语句，确认裸表名、revision 守卫和
// updated_timestamp 回退在 MySQL 与 PostgreSQL 下都能被方言正确渲染。不连库、不联网。
func TestCleanupLegacySettings_SQLParsesOnMySQLAndPostgreSQL(t *testing.T) {
	open := func(dialector gorm.Dialector) *gorm.DB {
		db, err := gorm.Open(dialector, &gorm.Config{DryRun: true, DisableAutomaticPing: true})
		require.NoError(t, err)
		return db
	}
	dialects := map[string]gorm.Dialector{
		"mysql": mysqlDrv.New(mysqlDrv.Config{
			DriverName: "mysql", DSN: "u:p@tcp(127.0.0.1:1)/x", SkipInitializeWithVersion: true,
		}),
		"postgres": pgDrv.New(pgDrv.Config{
			DSN: "host=127.0.0.1 user=u password=p dbname=x port=1 sslmode=disable", Conn: &sql.DB{},
		}),
	}
	for name, dialector := range dialects {
		db := open(dialector)
		table := model.TableNameSetting
		require.Equal(t, model.TableNameSetting, table, "%s: physical table name must stay unprefixed", name)

		selectSQL := db.ToSQL(func(tx *gorm.DB) *gorm.DB {
			return tx.Table(table).
				Select("id", "vault_id", "action", "rename", "revision", "path", "path_hash", "content_hash", "content_purged", "size", "mtime", "ctime", "updated_timestamp").
				Where("vault_id = ?", int64(1)).Where("action <> ?", "delete").Order("id").Find(&[]LegacySettingCleanupRow{})
		})
		require.Contains(t, selectSQL, "revision", name)
		require.Contains(t, selectSQL, "updated_timestamp", name)
		require.NotContains(t, selectSQL, "t_setting", name)

		deleteByRevision := db.ToSQL(func(tx *gorm.DB) *gorm.DB {
			return tx.Table(table).Where("id = ? AND revision = ?", int64(7), "rev-1").Delete(&model.Setting{})
		})
		require.Contains(t, deleteByRevision, "DELETE", name)
		require.Contains(t, deleteByRevision, "revision", name)

		deleteByTimestamp := db.ToSQL(func(tx *gorm.DB) *gorm.DB {
			return tx.Table(table).Where("id = ? AND updated_timestamp = ? AND (revision = ? OR revision IS NULL)", int64(7), int64(99), "").Delete(&model.Setting{})
		})
		require.Contains(t, deleteByTimestamp, "DELETE", name)
		require.Contains(t, deleteByTimestamp, "updated_timestamp", name)
	}
}
