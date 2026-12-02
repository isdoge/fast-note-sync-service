package service

import (
	"context"
	"os"
	"path/filepath"
	"strings"

	"github.com/haierkeys/fast-note-sync-service/internal/dto"
	"gopkg.in/yaml.v3"
)

const (
	legacyScanMaxDepth   = 3
	legacyScanMaxDirs    = 500
	legacyStateFileName  = ".fns_state.json"
	legacyConfigMaxBytes = 64 * 1024
)

func shouldSkipLegacyScanDir(name string) bool {
	switch name {
	case ".git", ".obsidian", ".trash", nativeDirInternalDir, "node_modules":
		return true
	default:
		return false
	}
}

// DetectLegacyCandidates performs a bounded breadth-first scan of configured
// allowed-roots for directories containing legacy FastNodeSync-CLI state files (.fns_state.json).
// DetectLegacyCandidates 在已配置的 allowed-roots 下执行受限广度优先扫描，
// 查找包含旧版 FastNodeSync-CLI 状态文件（.fns_state.json）的候选目录。
func (s *nativeDirService) DetectLegacyCandidates(ctx context.Context) ([]*dto.NativeDirectoryLegacyCandidate, bool, error) {
	candidates := make([]*dto.NativeDirectoryLegacyCandidate, 0)
	roots := s.cfg().AllowedRoots
	if len(roots) == 0 {
		return candidates, false, nil
	}

	type queueItem struct {
		dir   string
		depth int
	}

	visitedDirs := 0
	truncated := false
	seenDirs := make(map[string]struct{})

	for _, rawRoot := range roots {
		if ctx.Err() != nil {
			return candidates, truncated, ctx.Err()
		}
		trimmed := strings.TrimSpace(rawRoot)
		if trimmed == "" {
			continue
		}
		cleanedRoot := filepath.Clean(trimmed)
		rootInfo, err := os.Stat(cleanedRoot)
		if err != nil || !rootInfo.IsDir() {
			continue
		}

		queue := []queueItem{{dir: cleanedRoot, depth: 0}}
		for len(queue) > 0 {
			if ctx.Err() != nil {
				return candidates, truncated, ctx.Err()
			}
			item := queue[0]
			queue = queue[1:]

			if _, seen := seenDirs[item.dir]; seen {
				continue
			}
			if visitedDirs >= legacyScanMaxDirs {
				truncated = true
				return candidates, truncated, nil
			}
			seenDirs[item.dir] = struct{}{}
			visitedDirs++

			stateInfo, stateErr := os.Lstat(filepath.Join(item.dir, legacyStateFileName))
			if stateErr == nil && stateInfo.Mode().IsRegular() {
				rel, relErr := filepath.Rel(cleanedRoot, item.dir)
				if relErr == nil {
					relSlash := filepath.ToSlash(rel)
					if relSlash == "." {
						relSlash = ""
					}
					_, markerErr := os.Lstat(filepath.Join(item.dir, nativeDirInternalDir, "marker.json"))
					candidates = append(candidates, &dto.NativeDirectoryLegacyCandidate{
						Root:            rawRoot,
						RelativePath:    relSlash,
						Path:            item.dir,
						HasStateFile:    true,
						AlreadyAdopted:  markerErr == nil,
						SuggestedConfig: readNearbyLegacyConfigHint(cleanedRoot, item.dir),
					})
				}
			}

			if item.depth >= legacyScanMaxDepth {
				continue
			}
			entries, readErr := os.ReadDir(item.dir)
			if readErr != nil {
				continue
			}
			for _, entry := range entries {
				if entry.Type()&os.ModeSymlink != 0 || !entry.IsDir() {
					continue
				}
				if shouldSkipLegacyScanDir(entry.Name()) {
					continue
				}
				queue = append(queue, queueItem{
					dir:   filepath.Join(item.dir, entry.Name()),
					depth: item.depth + 1,
				})
			}
		}
	}

	return candidates, truncated, nil
}

// readNearbyLegacyConfigHint reads strictly non-sensitive defaults (vault and
// sync filters) from config.yaml/yml in candidateDir or its parent when both
// stay inside cleanedRoot. Credentials are never decoded or returned.
// readNearbyLegacyConfigHint 从候选目录或仍在白名单根内的上级目录读取
// config.yaml/yml 的非敏感默认值（仅 vault 与 sync 过滤字段），严禁解码或返回凭据。
func readNearbyLegacyConfigHint(cleanedRoot, candidateDir string) *dto.NativeDirectoryLegacyConfigHint {
	resolvedRoot, err := filepath.EvalSymlinks(cleanedRoot)
	if err != nil {
		return nil
	}
	dirs := []string{candidateDir}
	if parentDir := filepath.Dir(candidateDir); candidateDir != cleanedRoot && parentDir != candidateDir && pathWithin(cleanedRoot, parentDir) {
		dirs = append(dirs, parentDir)
	}
	for _, dir := range dirs {
		for _, name := range []string{"config.yaml", "config.yml"} {
			candidateFile := filepath.Join(dir, name)
			info, statErr := os.Lstat(candidateFile)
			if statErr != nil || info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > legacyConfigMaxBytes {
				continue
			}
			resolvedFile, evalErr := filepath.EvalSymlinks(candidateFile)
			if evalErr != nil || !pathWithin(resolvedRoot, resolvedFile) {
				continue
			}
			rawBytes, readErr := os.ReadFile(resolvedFile)
			if readErr != nil {
				continue
			}
			var parsed struct {
				Server struct {
					Vault string `yaml:"vault"`
				} `yaml:"server"`
				Sync struct {
					SyncNotes       *bool    `yaml:"sync_notes"`
					SyncFiles       *bool    `yaml:"sync_files"`
					SyncConfig      *bool    `yaml:"sync_config"`
					ExcludePatterns []string `yaml:"exclude_patterns"`
				} `yaml:"sync"`
			}
			if yamlErr := yaml.Unmarshal(rawBytes, &parsed); yamlErr != nil {
				continue
			}
			vaultName := strings.TrimSpace(parsed.Server.Vault)
			excludes := normalizeExcludePatterns(parsed.Sync.ExcludePatterns)
			if vaultName == "" && parsed.Sync.SyncNotes == nil && parsed.Sync.SyncFiles == nil && parsed.Sync.SyncConfig == nil && len(excludes) == 0 {
				continue
			}
			hint := &dto.NativeDirectoryLegacyConfigHint{
				VaultName:          vaultName,
				IncludeNotes:       parsed.Sync.SyncNotes,
				IncludeAttachments: parsed.Sync.SyncFiles,
				IncludeSettings:    parsed.Sync.SyncConfig,
			}
			if len(excludes) > 0 {
				hint.ExcludePatterns = excludes
			}
			return hint
		}
	}
	return nil
}
