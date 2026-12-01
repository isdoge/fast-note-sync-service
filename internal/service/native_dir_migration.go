package service

import (
	"context"
	"os"
	"path/filepath"
	"strings"

	"github.com/haierkeys/fast-note-sync-service/internal/dto"
)

const (
	legacyScanMaxDepth  = 3
	legacyScanMaxDirs   = 500
	legacyStateFileName = ".fns_state.json"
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
						Root:           rawRoot,
						RelativePath:   relSlash,
						Path:           item.dir,
						HasStateFile:   true,
						AlreadyAdopted: markerErr == nil,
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
