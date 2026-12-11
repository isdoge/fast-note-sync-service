package service

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	appconfig "github.com/haierkeys/fast-note-sync-service/internal/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNativeDirDetectLegacyCandidates(t *testing.T) {
	t.Run("empty allowed roots returns non-nil empty slice", func(t *testing.T) {
		svc := newNativeDirTestServiceWithConfig(&nativeDirStubRepo{}, appconfig.NativeDirectoryConfig{})
		got, truncated, err := svc.DetectLegacyCandidates(context.Background())
		require.NoError(t, err)
		assert.False(t, truncated)
		assert.NotNil(t, got)
		assert.Empty(t, got)
	})

	t.Run("finds state files, checks marker adoption, skips ignored and symlinked dirs", func(t *testing.T) {
		rootA := t.TempDir()
		rootB := t.TempDir()
		outside := t.TempDir()

		// RootB itself has a legacy state file and is not yet adopted.
		require.NoError(t, os.WriteFile(filepath.Join(rootB, legacyStateFileName), []byte(`{}`), 0o644))

		// RootA nested subdir depth 2 with marker -> alreadyAdopted = true.
		adoptedDir := filepath.Join(rootA, "vaults", "doge")
		require.NoError(t, os.MkdirAll(filepath.Join(adoptedDir, nativeDirInternalDir), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(adoptedDir, legacyStateFileName), []byte(`{}`), 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(adoptedDir, nativeDirInternalDir, "marker.json"), []byte(`{}`), 0o644))

		// Ignored dirs (.git, .obsidian) must not be scanned.
		require.NoError(t, os.MkdirAll(filepath.Join(rootA, ".git"), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(rootA, ".git", legacyStateFileName), []byte(`{}`), 0o644))
		require.NoError(t, os.MkdirAll(filepath.Join(rootA, ".obsidian"), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(rootA, ".obsidian", legacyStateFileName), []byte(`{}`), 0o644))

		// Depth 4 (> legacyScanMaxDepth=3) must not be reached.
		tooDeep := filepath.Join(rootA, "d1", "d2", "d3", "d4")
		require.NoError(t, os.MkdirAll(tooDeep, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(tooDeep, legacyStateFileName), []byte(`{}`), 0o644))

		// Symlinked dir must be skipped.
		require.NoError(t, os.WriteFile(filepath.Join(outside, legacyStateFileName), []byte(`{}`), 0o644))
		_ = os.Symlink(outside, filepath.Join(rootA, "sym"))

		svc := newNativeDirTestServiceWithConfig(&nativeDirStubRepo{}, appconfig.NativeDirectoryConfig{
			AllowedRoots: []string{rootA, rootB, filepath.Join(rootA, "nonexistent-root")},
		})
		got, truncated, err := svc.DetectLegacyCandidates(context.Background())
		require.NoError(t, err)
		assert.False(t, truncated)
		require.Len(t, got, 2)

		assert.Equal(t, rootA, got[0].Root)
		assert.Equal(t, "vaults/doge", got[0].RelativePath)
		assert.Equal(t, adoptedDir, got[0].Path)
		assert.True(t, got[0].HasStateFile)
		assert.True(t, got[0].AlreadyAdopted)

		assert.Equal(t, rootB, got[1].Root)
		assert.Equal(t, "", got[1].RelativePath)
		assert.Equal(t, rootB, got[1].Path)
		assert.True(t, got[1].HasStateFile)
		assert.False(t, got[1].AlreadyAdopted)
	})

	t.Run("extracts non-sensitive nearby config defaults strictly within allowed-roots", func(t *testing.T) {
		rootAllowed := t.TempDir()
		outerParent := t.TempDir()
		rootOutsideCheck := filepath.Join(outerParent, "vault")
		require.NoError(t, os.MkdirAll(rootOutsideCheck, 0o755))

		// Config sits in parent of candidate, both inside rootAllowed.
		candParent := filepath.Join(rootAllowed, "cli")
		candDir := filepath.Join(candParent, "vault")
		require.NoError(t, os.MkdirAll(candDir, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(candDir, legacyStateFileName), []byte(`{}`), 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(candParent, "config.yaml"), []byte(`
server:
  api: https://secret.example.invalid
  token: super-secret-api-token
  vault: doge
sync:
  sync_notes: true
  sync_files: false
  sync_config: true
  exclude_patterns:
    - .git/**
    - .qoder/**
`), 0o600))

		// Config in outerParent sits OUTSIDE rootOutsideCheck and must never be read.
		require.NoError(t, os.WriteFile(filepath.Join(rootOutsideCheck, legacyStateFileName), []byte(`{}`), 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(outerParent, "config.yaml"), []byte("server:\n  vault: should-not-leak\n"), 0o600))

		// Symlinked config in another root must be ignored.
		symRoot := filepath.Join(outerParent, "symvault")
		require.NoError(t, os.MkdirAll(symRoot, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(symRoot, legacyStateFileName), []byte(`{}`), 0o644))
		_ = os.Symlink(filepath.Join(outerParent, "config.yaml"), filepath.Join(symRoot, "config.yaml"))

		// Oversized config (> 64KB) must be ignored.
		bigRoot := filepath.Join(outerParent, "bigvault")
		require.NoError(t, os.MkdirAll(bigRoot, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(bigRoot, legacyStateFileName), []byte(`{}`), 0o644))
		bigCfg := "server:\n  vault: big\n# " + strings.Repeat("x", legacyConfigMaxBytes) + "\n"
		require.NoError(t, os.WriteFile(filepath.Join(bigRoot, "config.yaml"), []byte(bigCfg), 0o644))

		svc := newNativeDirTestServiceWithConfig(&nativeDirStubRepo{}, appconfig.NativeDirectoryConfig{
			AllowedRoots: []string{rootAllowed, rootOutsideCheck, symRoot, bigRoot},
		})
		got, _, err := svc.DetectLegacyCandidates(context.Background())
		require.NoError(t, err)
		require.Len(t, got, 4)

		rawJSON, err := json.Marshal(got)
		require.NoError(t, err)
		assert.NotContains(t, string(rawJSON), "super-secret-api-token")
		assert.NotContains(t, string(rawJSON), "secret.example.invalid")
		assert.NotContains(t, string(rawJSON), "should-not-leak")

		require.NotNil(t, got[0].SuggestedConfig)
		assert.Equal(t, "doge", got[0].SuggestedConfig.VaultName)
		require.NotNil(t, got[0].SuggestedConfig.IncludeNotes)
		assert.True(t, *got[0].SuggestedConfig.IncludeNotes)
		require.NotNil(t, got[0].SuggestedConfig.IncludeAttachments)
		assert.False(t, *got[0].SuggestedConfig.IncludeAttachments)
		require.NotNil(t, got[0].SuggestedConfig.IncludeSettings)
		assert.True(t, *got[0].SuggestedConfig.IncludeSettings)
		assert.Equal(t, []string{".git/**", ".qoder/**"}, got[0].SuggestedConfig.ExcludePatterns)

		assert.Nil(t, got[1].SuggestedConfig)
		assert.Nil(t, got[2].SuggestedConfig)
		assert.Nil(t, got[3].SuggestedConfig)
	})
}
