package service

import (
	"context"
	"os"
	"path/filepath"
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
}
