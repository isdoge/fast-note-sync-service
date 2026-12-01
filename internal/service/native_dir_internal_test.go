package service

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	appconfig "github.com/haierkeys/fast-note-sync-service/internal/config"
	"github.com/haierkeys/fast-note-sync-service/internal/domain"
	"github.com/haierkeys/fast-note-sync-service/pkg/code"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
)

// nativeDirStubRepo implements only the methods the tested helpers reach.
// nativeDirStubRepo 只实现被测辅助函数会用到的方法。
type nativeDirStubRepo struct {
	domain.NativeDirRepository
	mapping *domain.NativeDirMapping
	pending map[string]bool
	updated []*domain.NativeDirMapping
}

func (r *nativeDirStubRepo) GetMapping(context.Context, uint64) (*domain.NativeDirMapping, error) {
	return r.mapping, nil
}

func (r *nativeDirStubRepo) ListPendingConflictPaths(context.Context, uint64) (map[string]bool, error) {
	return r.pending, nil
}

func (r *nativeDirStubRepo) UpdateMapping(_ context.Context, m *domain.NativeDirMapping) error {
	r.updated = append(r.updated, m)
	return nil
}

func newNativeDirTestService(repo domain.NativeDirRepository) *nativeDirService {
	cfg := appconfig.NativeDirectoryConfig{
		MaxDeletionsPerCycle: 50,
		MaxDeletionPercent:   20,
	}
	return newNativeDirTestServiceWithConfig(repo, cfg)
}

func newNativeDirTestServiceWithConfig(repo domain.NativeDirRepository, cfg appconfig.NativeDirectoryConfig) *nativeDirService {
	svc := NewNativeDirectoryService(
		repo, nil, nil, nil, nil, nil,
		zap.NewNop(),
		func() appconfig.NativeDirectoryConfig { return cfg },
		nil, "",
	)
	return svc.(*nativeDirService)
}

func TestNativeDirPathSafety(t *testing.T) {
	assert.True(t, pathWithin("/srv/mirror", "/srv/mirror/a.md"))
	assert.True(t, pathWithin("/srv/mirror", "/srv/mirror"))
	assert.False(t, pathWithin("/srv/mirror", "/srv/mirror-other/a.md"))
	assert.False(t, pathWithin("/srv/mirror", "/srv"))
	assert.True(t, pathsOverlap("/srv/mirror", "/srv/mirror/sub"))
	assert.True(t, pathsOverlap("/srv/mirror/sub", "/srv/mirror"))
	assert.False(t, pathsOverlap("/srv/mirror", "/srv/mirror2"))

	base := t.TempDir()
	root := filepath.Join(base, "root")
	require.NoError(t, os.MkdirAll(filepath.Join(root, "nested"), 0o755))
	realRoot, err := filepath.EvalSymlinks(root)
	require.NoError(t, err)

	roots, err := canonicalAllowedRoots([]string{root, filepath.Join(base, "does-not-exist")})
	require.NoError(t, err)
	require.Len(t, roots, 1, "nonexistent roots must be skipped")
	assert.Equal(t, realRoot, roots[0])

	got, rel, ok := matchAllowedRootContaining(filepath.Join(realRoot, "nested"), roots)
	require.True(t, ok)
	assert.Equal(t, realRoot, got)
	assert.Equal(t, "nested", rel)

	_, _, ok = matchAllowedRootContaining(filepath.Join(base, "outside"), roots)
	assert.False(t, ok, "sibling directory outside the allowed root must not match")

	_, _, ok = matchAllowedRootContaining(realRoot, roots)
	require.True(t, ok, "the allowed root itself is addressable")

	_, ok = matchAllowedRoot(realRoot, roots)
	assert.True(t, ok)
}

func TestNativeDirLocalClassification(t *testing.T) {
	m := &domain.NativeDirMapping{IncludeNotes: true, IncludeFiles: true}
	kind, ok := nativeDirClassifyLocal("a.md", m)
	assert.True(t, ok)
	assert.Equal(t, domain.NativeDirKindNote, kind)
	kind, ok = nativeDirClassifyLocal("attachments/a.png", m)
	assert.True(t, ok)
	assert.Equal(t, domain.NativeDirKindFile, kind)
	_, ok = nativeDirClassifyLocal(".obsidian/app.json", m)
	assert.False(t, ok, "settings need IncludeSettings")

	m.IncludeSettings = true
	kind, ok = nativeDirClassifyLocal(".obsidian/app.json", m)
	assert.True(t, ok)
	assert.Equal(t, domain.NativeDirKindSetting, kind)

	m.IncludeNotes = false
	_, ok = nativeDirClassifyLocal("a.md", m)
	assert.False(t, ok)
}

func TestNativeDirPlanDecisions(t *testing.T) {
	const hashA, hashB = "hash-a", "hash-b"
	server := func(hash string) *nativeDirServerEntry {
		return &nativeDirServerEntry{Kind: domain.NativeDirKindNote, Path: "a.md", Hash: hash, Revision: "rev-1", ID: 7}
	}
	local := func(hash string) *nativeDirLocalEntry {
		return &nativeDirLocalEntry{Path: "a.md", Hash: hash, Size: 1}
	}
	item := func(base, state string) *domain.NativeDirItem {
		return &domain.NativeDirItem{Path: "a.md", Kind: domain.NativeDirKindNote, BaseHash: base, State: state}
	}
	tombstone := &nativeDirServerEntry{Kind: domain.NativeDirKindNote, Path: "a.md", Tombstone: true}

	cases := []struct {
		name string
		mode string
		se   *nativeDirServerEntry
		le   *nativeDirLocalEntry
		it   *domain.NativeDirItem
		want string
	}{
		{"identical pair", domain.NativeDirModeBidirectional, server(hashA), local(hashA), item(hashA, domain.NativeDirItemStateSynced), nativeDirPlanSync},
		{"no baseline both present", domain.NativeDirModeBidirectional, server(hashA), local(hashB), nil, nativeDirPlanConflict},
		{"server changed", domain.NativeDirModeBidirectional, server(hashB), local(hashA), item(hashA, domain.NativeDirItemStateSynced), nativeDirPlanMaterialize},
		{"local changed", domain.NativeDirModeBidirectional, server(hashA), local(hashB), item(hashA, domain.NativeDirItemStateSynced), nativeDirPlanUpload},
		{"local changed readonly", domain.NativeDirModeReadonly, server(hashA), local(hashB), item(hashA, domain.NativeDirItemStateSynced), nativeDirPlanIgnore},
		{"both changed", domain.NativeDirModeBidirectional, server(hashB), local("hash-c"), item(hashA, domain.NativeDirItemStateSynced), nativeDirPlanConflict},
		{"local deleted", domain.NativeDirModeBidirectional, server(hashA), nil, item(hashA, domain.NativeDirItemStateSynced), nativeDirPlanDeleteServer},
		{"local deleted readonly", domain.NativeDirModeReadonly, server(hashA), nil, item(hashA, domain.NativeDirItemStateSynced), nativeDirPlanMaterialize},
		{"server changed while local deleted", domain.NativeDirModeBidirectional, server(hashB), nil, item(hashA, domain.NativeDirItemStateSynced), nativeDirPlanConflict},
		{"new local file", domain.NativeDirModeBidirectional, nil, local(hashA), nil, nativeDirPlanUpload},
		{"new local file readonly", domain.NativeDirModeReadonly, nil, local(hashA), nil, nativeDirPlanIgnore},
		{"server deleted local untouched", domain.NativeDirModeBidirectional, tombstone, local(hashA), item(hashA, domain.NativeDirItemStateSynced), nativeDirPlanDeleteLocal},
		{"server deleted local edited", domain.NativeDirModeBidirectional, tombstone, local(hashB), item(hashA, domain.NativeDirItemStateSynced), nativeDirPlanConflict},
		{"new local file against tombstone", domain.NativeDirModeBidirectional, tombstone, local(hashA), nil, nativeDirPlanConflict},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := &domain.NativeDirMapping{ID: 1, Mode: tc.mode, IncludeNotes: true, IncludeFiles: true}
			mapping := map[string]*nativeDirServerEntry{}
			if tc.se != nil {
				mapping[tc.se.Path] = tc.se
			}
			locals := map[string]*nativeDirLocalEntry{}
			if tc.le != nil {
				locals[tc.le.Path] = tc.le
			}
			items := map[string]*domain.NativeDirItem{}
			if tc.it != nil {
				items[tc.it.Path] = tc.it
			}
			repo := &nativeDirStubRepo{}
			svc := newNativeDirTestService(repo)
			plan, err := svc.buildPlan(context.Background(), m, mapping, locals, items)
			require.NoError(t, err)
			require.Len(t, plan.Actions, 1)
			assert.Equal(t, tc.want, plan.Actions[0].Action)
		})
	}
}

func TestNativeDirDeletionGuard(t *testing.T) {
	newPlan := func(deletions, total int) *nativeDirPlan {
		return &nativeDirPlan{Deletions: deletions, Total: total}
	}

	repo := &nativeDirStubRepo{mapping: &domain.NativeDirMapping{ID: 5, Enabled: true}}
	svc := newNativeDirTestService(repo)
	m := &domain.NativeDirMapping{ID: 5, Enabled: true}

	require.NoError(t, svc.applyDeletionGuard(context.Background(), m, newPlan(20, 100), nil),
		"20% is within the default limit")
	assert.Empty(t, repo.updated)

	err := svc.applyDeletionGuard(context.Background(), m, newPlan(21, 100), nil)
	require.Error(t, err)
	var paused *errNativeDirGuardPaused
	require.ErrorAs(t, err, &paused)
	assert.Equal(t, domain.NativeDirStatusPaused, m.Status)
	require.Len(t, repo.updated, 1)
	assert.Contains(t, m.LastError, "deletion guard")

	// Absolute limit wins even when the percentage is tiny.
	repo.updated = nil
	m2 := &domain.NativeDirMapping{ID: 6, Enabled: true}
	require.Error(t, svc.applyDeletionGuard(context.Background(), m2, newPlan(51, 100000), nil))
	assert.Equal(t, domain.NativeDirStatusPaused, m2.Status)

	// No deletions never trips the guard.
	require.NoError(t, svc.applyDeletionGuard(context.Background(), &domain.NativeDirMapping{ID: 7}, newPlan(0, 100), nil))
}

func TestNativeDirRenameDetection(t *testing.T) {
	serverEntry := &nativeDirServerEntry{
		Kind: domain.NativeDirKindNote, Path: "old.md", PathHash: "ph-old", Hash: "h1", ID: 3,
	}
	localEntry := &nativeDirLocalEntry{Path: "new.md", Hash: "h1", Size: 10}
	plan := &nativeDirPlan{
		Deletions: 1,
		Total:     1,
		Actions: []*nativeDirPlanAction{
			{Action: nativeDirPlanDeleteServer, Path: "old.md", Kind: domain.NativeDirKindNote, Reason: "local_deleted", Server: serverEntry, Item: &domain.NativeDirItem{Path: "old.md", BaseHash: "h1"}},
			{Action: nativeDirPlanUpload, Path: "new.md", Kind: domain.NativeDirKindNote, Reason: "local_only", Local: localEntry},
		},
	}
	detectRenameActions(plan)

	var rename *nativeDirPlanAction
	for _, a := range plan.Actions {
		if a.Action == nativeDirPlanRename {
			rename = a
		}
	}
	require.NotNil(t, rename)
	assert.Equal(t, "old.md", rename.RenameFrom)
	assert.Equal(t, "new.md", rename.Path)
	assert.Equal(t, 0, plan.Deletions, "a folded rename is not a deletion")

	// Two uploads with the same hash are ambiguous and must not be folded.
	plan2 := &nativeDirPlan{
		Deletions: 1,
		Total:     2,
		Actions: []*nativeDirPlanAction{
			{Action: nativeDirPlanDeleteServer, Path: "old.md", Kind: domain.NativeDirKindNote, Reason: "local_deleted", Server: serverEntry, Item: &domain.NativeDirItem{Path: "old.md", BaseHash: "h1"}},
			{Action: nativeDirPlanUpload, Path: "a.md", Kind: domain.NativeDirKindNote, Local: &nativeDirLocalEntry{Path: "a.md", Hash: "h1"}},
			{Action: nativeDirPlanUpload, Path: "b.md", Kind: domain.NativeDirKindNote, Local: &nativeDirLocalEntry{Path: "b.md", Hash: "h1"}},
		},
	}
	detectRenameActions(plan2)
	for _, a := range plan2.Actions {
		assert.NotEqual(t, nativeDirPlanRename, a.Action)
	}
	assert.Equal(t, 1, plan2.Deletions)
}

func TestNativeDirAtomicWrite(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "note.md")

	require.NoError(t, nativeDirWriteFileAtomic(target, []byte("first"), 0))
	got, err := os.ReadFile(target)
	require.NoError(t, err)
	assert.Equal(t, "first", string(got))

	require.NoError(t, nativeDirWriteFileAtomic(target, []byte("second"), 0))
	got, err = os.ReadFile(target)
	require.NoError(t, err)
	assert.Equal(t, "second", string(got))

	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	assert.Len(t, entries, 1, "temporary files must not be left behind")

	link := filepath.Join(dir, "link.md")
	require.NoError(t, os.Symlink(target, link))
	err = nativeDirWriteFileAtomic(link, []byte("hijack"), 0)
	require.Error(t, err, "writing through a symlink must be refused")
	got, readErr := os.ReadFile(target)
	require.NoError(t, readErr)
	assert.Equal(t, "second", string(got))
}

func TestNativeDirActionsRequireAdoption(t *testing.T) {
	enabled := true
	cfg := appconfig.NativeDirectoryConfig{Enabled: &enabled}
	mapping := &domain.NativeDirMapping{
		ID: 9, Name: "m", Mode: domain.NativeDirModeBidirectional,
		Enabled: true, Initialized: false, Status: domain.NativeDirStatusIdle,
	}
	repo := &nativeDirStubRepo{mapping: mapping}
	svc := newNativeDirTestServiceWithConfig(repo, cfg)

	for _, action := range []string{NativeDirectoryActionEnable, NativeDirectoryActionRescan, NativeDirectoryActionResume} {
		_, err := svc.Action(context.Background(), mapping.ID, action)
		require.Error(t, err, action)
		assert.Contains(t, err.Error(), "adopt", action)
	}
	assert.Empty(t, repo.updated, "rejected actions must not persist a running mapping")
	assert.Empty(t, svc.runtimes, "rejected actions must not start a runtime")
}

func TestNativeDirGlobalSwitchOffRejectsRuntimeActions(t *testing.T) {
	cfg := appconfig.NativeDirectoryConfig{} // Enabled defaults to false
	mapping := &domain.NativeDirMapping{ID: 11, Enabled: true, Initialized: true}
	repo := &nativeDirStubRepo{mapping: mapping}
	svc := newNativeDirTestServiceWithConfig(repo, cfg)

	for _, action := range []string{NativeDirectoryActionEnable, NativeDirectoryActionRescan, NativeDirectoryActionResume} {
		_, err := svc.Action(context.Background(), mapping.ID, action)
		require.Error(t, err, action)
		assert.True(t, errors.Is(err, code.ErrorNativeDirDisabled), "expected disabled error for %s", action)
	}
}
