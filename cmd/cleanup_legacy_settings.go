package cmd

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"

	internalApp "github.com/haierkeys/fast-note-sync-service/internal/app"
	"github.com/haierkeys/fast-note-sync-service/internal/dao"
	"github.com/haierkeys/fast-note-sync-service/pkg/fileurl"
	"github.com/haierkeys/fast-note-sync-service/pkg/logger"

	"github.com/spf13/cobra"
	"go.uber.org/zap"
)

func init() {
	rootCmd.AddCommand(newLegacySettingsCommand(cleanupLegacySettings))
}

func newLegacySettingsCommand(run func(string, dao.LegacySettingCleanupOptions) error) *cobra.Command {
	var configPath, dir string
	var patterns []string
	var vaults []string
	var backupPath string
	var dryRun bool
	var includeDeleted bool

	cleanupCmd := &cobra.Command{
		Use:   "cleanup-legacy-settings --pattern <regex> [--pattern <regex>...] [--vault <name>] (--dry-run | --backup <file>)",
		Short: "Backup and remove legacy/excluded setting rows",
		Long: "One-off cleanup for setting rows left behind after client-side sync exclusions changed. " +
			"Use --dry-run first: it reports matching settings without deleting them or creating a backup. " +
			"A real run removes settings and their history and requires --backup; a JSONL backup including both is written with " +
			"0600 to a new file before any deletion, and nothing is deleted if the backup fails.",
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) != 0 {
				return fmt.Errorf("unexpected arguments: use --vault and --pattern to limit cleanup")
			}
			if len(patterns) == 0 {
				return fmt.Errorf("at least one --pattern regex is required")
			}
			if !dryRun && strings.TrimSpace(backupPath) == "" {
				return fmt.Errorf("--backup <file> is required unless --dry-run is set")
			}
			// 未传库名才表示全部库，拒绝空变量和重复参数意外扩大范围。
			var vault string
			if len(vaults) > 0 {
				if len(vaults) != 1 || strings.TrimSpace(vaults[0]) == "" {
					return fmt.Errorf("--vault requires a single non-empty name")
				}
				vault = vaults[0]
			}
			// 与 run 一样，在探测默认配置和解析相对存储路径之前切换目录。
			if dir != "" {
				original, err := os.Getwd()
				if err != nil {
					return err
				}
				if err := os.Chdir(dir); err != nil {
					return fmt.Errorf("change working directory: %w", err)
				}
				defer func() { _ = os.Chdir(original) }()
			}
			return run(configPath, dao.LegacySettingCleanupOptions{
				Patterns: patterns, Vault: vault, DryRun: dryRun,
				BackupPath: backupPath, IncludeDeleted: includeDeleted,
			})
		},
	}
	fs := cleanupCmd.Flags()
	fs.StringVarP(&dir, "dir", "d", "", "service working directory for config, storage and backup paths")
	fs.StringVarP(&configPath, "config", "c", "", "config file path (default: config/config.yaml)")
	fs.StringArrayVar(&patterns, "pattern", nil, "regex matched against normalized setting path (repeatable)")
	fs.StringArrayVar(&vaults, "vault", nil, "restrict to this vault name across users (once)")
	fs.StringVar(&backupPath, "backup", "", "JSONL backup path required before deleting")
	fs.BoolVar(&dryRun, "dry-run", false, "report matches without backing up or deleting settings")
	fs.BoolVar(&includeDeleted, "include-deleted", false, "also include delete tombstones")
	return cleanupCmd
}

func cleanupLegacySettings(configPath string, opts dao.LegacySettingCleanupOptions) error {
	if configPath == "" {
		if fileurl.IsExist("config/config-dev.yaml") {
			configPath = "config/config-dev.yaml"
		} else if fileurl.IsExist("config.yaml") {
			configPath = "config.yaml"
		} else {
			configPath = "config/config.yaml"
		}
	}
	appConfig, configRealpath, err := internalApp.LoadConfig(configPath)
	if err != nil {
		return fmt.Errorf("failed to load config: %w", err)
	}
	bootstrapLogger.Info("loading config", zap.String("path", configRealpath))

	lg, err := logger.NewLogger(logger.Config{
		Level:      appConfig.Log.Level,
		File:       appConfig.Log.File,
		Production: appConfig.Log.Production,
	})
	if err != nil {
		return fmt.Errorf("failed to init logger: %w", err)
	}
	defer func() { _ = lg.Sync() }()

	dbConfig := appConfig.Database
	dbConfig.RunMode = appConfig.Server.RunMode
	userDbConfig := appConfig.UserDatabase
	userDbConfig.RunMode = appConfig.Server.RunMode
	if dbConfig.Type == "" || dbConfig.Type == "sqlite" {
		if _, err := os.Stat(dbConfig.Path); err != nil {
			return fmt.Errorf("expected an existing SQLite database: %w", err)
		}
	}
	db, err := dao.NewEngine(dbConfig, lg)
	if err != nil {
		return fmt.Errorf("failed to init database: %w", err)
	}
	ctx := context.Background()
	daoObj := dao.New(db, ctx, dao.WithConfig(&dbConfig), dao.WithUserDatabaseConfig(&userDbConfig), dao.WithLogger(lg), dao.WithExistingTenantsOnly())

	result, err := daoObj.CleanupLegacySettings(ctx, opts)
	if err != nil {
		return fmt.Errorf("cleanup failed: %w", err)
	}
	if err := json.NewEncoder(os.Stdout).Encode(result); err != nil {
		return err
	}
	if result.DryRun {
		bootstrapLogger.Info("dry-run complete", zap.Int("matched", result.Matched))
	} else {
		bootstrapLogger.Info("cleanup complete",
			zap.Int("matched", result.Matched),
			zap.Int("deleted", result.Deleted),
			zap.String("backup", result.BackupFile))
	}
	if len(result.Warnings) > 0 {
		os.Exit(2)
	}
	return nil
}
