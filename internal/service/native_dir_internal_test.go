package service

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	appconfig "github.com/haierkeys/fast-note-sync-service/internal/config"
	"github.com/haierkeys/fast-note-sync-service/internal/domain"
	"github.com/haierkeys/fast-note-sync-service/internal/dto"
	"github.com/haierkeys/fast-note-sync-service/pkg/code"
	"github.com/haierkeys/fast-note-sync-service/pkg/util"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
)

// nativeDirStubRepo implements only the methods the tested helpers reach.
// nativeDirStubRepo 只实现被测辅助函数会用到的方法。
type nativeDirStubRepo struct {
	domain.NativeDirRepository
	mapping      *domain.NativeDirMapping
	pending      map[string]bool
	updated      []*domain.NativeDirMapping
	syncedCounts *domain.NativeDirSyncedCounts
	syncedErr    error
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

func (r *nativeDirStubRepo) CountSyncedItemsByKind(context.Context, uint64) (*domain.NativeDirSyncedCounts, error) {
	return r.syncedCounts, r.syncedErr
}

func (r *nativeDirStubRepo) CountPendingTasks(context.Context, uint64) (int64, error) {
	return 0, nil
}

func (r *nativeDirStubRepo) CountFailedTasks(context.Context, uint64) (int64, error) {
	return 0, nil
}

func (r *nativeDirStubRepo) CountPendingConflicts(context.Context, uint64) (int64, error) {
	return 0, nil
}

func TestNativeDirToViewSyncedCountsAvailability(t *testing.T) {
	mapping := &domain.NativeDirMapping{ID: 42, Name: "m"}

	cases := []struct {
		name           string
		counts         *domain.NativeDirSyncedCounts
		err            error
		wantAvailable  bool
		wantFile       int64
		wantNote       int64
		wantAttachment int64
		wantFolder     int64
		wantSetting    int64
	}{
		{
			name:          "query failure hides counts",
			counts:        &domain.NativeDirSyncedCounts{Notes: 5, Files: 3},
			err:           errors.New("db down"),
			wantAvailable: false,
		},
		{
			name:          "nil counts without error hides counts",
			counts:        nil,
			wantAvailable: false,
		},
		{
			name:          "real zero baseline is available",
			counts:        &domain.NativeDirSyncedCounts{},
			wantAvailable: true,
		},
		{
			name:           "normal counts are available",
			counts:         &domain.NativeDirSyncedCounts{Notes: 2, Files: 1, Folders: 3, Settings: 4},
			wantAvailable:  true,
			wantFile:       7,
			wantNote:       2,
			wantAttachment: 1,
			wantFolder:     3,
			wantSetting:    4,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			repo := &nativeDirStubRepo{mapping: mapping, syncedCounts: tc.counts, syncedErr: tc.err}
			svc := newNativeDirTestService(repo)

			view := svc.toView(context.Background(), mapping)
			assert.Equal(t, tc.wantAvailable, view.SyncedCountsAvailable)
			assert.Equal(t, tc.wantFile, view.SyncedFileCount)
			assert.Equal(t, tc.wantNote, view.SyncedNoteCount)
			assert.Equal(t, tc.wantAttachment, view.SyncedAttachmentCount)
			assert.Equal(t, tc.wantFolder, view.SyncedFolderCount)
			assert.Equal(t, tc.wantSetting, view.SyncedSettingCount)

			raw, err := json.Marshal(view)
			require.NoError(t, err)
			var obj map[string]any
			require.NoError(t, json.Unmarshal(raw, &obj))
			assert.Equal(t, tc.wantAvailable, obj["syncedCountsAvailable"])
			for _, legacy := range []string{
				"syncedFileCount", "syncedNoteCount", "syncedAttachmentCount",
				"syncedFolderCount", "syncedSettingCount",
			} {
				assert.Contains(t, obj, legacy, "legacy count field %s must stay present", legacy)
			}
		})
	}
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

func TestNativeDirResolveMappingPath(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "vault-root")
	outside := filepath.Join(base, "outside")
	require.NoError(t, os.MkdirAll(root, 0o755))
	require.NoError(t, os.MkdirAll(outside, 0o755))
	require.NoError(t, os.Symlink(outside, filepath.Join(root, "escape")))

	realRoot, err := filepath.EvalSymlinks(root)
	require.NoError(t, err)

	svc := newNativeDirTestServiceWithConfig(&nativeDirStubRepo{}, appconfig.NativeDirectoryConfig{
		AllowedRoots: []string{root},
	})

	// 1. Root + empty relativePath maps directly to allowed root without climbing to its parent.
	gotRoot, gotRel, gotFull, err := svc.resolveMappingPath(&dto.NativeDirectoryMappingRequest{
		Root:         root,
		RelativePath: "",
	})
	require.NoError(t, err)
	assert.Equal(t, realRoot, gotRoot)
	assert.Equal(t, "", gotRel)
	assert.Equal(t, realRoot, gotFull)

	// 2. Full path matching the allowed root directly also succeeds.
	gotRoot, gotRel, gotFull, err = svc.resolveMappingPath(&dto.NativeDirectoryMappingRequest{
		Path: root,
	})
	require.NoError(t, err)
	assert.Equal(t, realRoot, gotRoot)
	assert.Equal(t, "", gotRel)
	assert.Equal(t, realRoot, gotFull)

	// 3. Direct subdirectory before and after creation on disk.
	wantSub := filepath.Join(realRoot, "doge")
	gotRoot, gotRel, gotFull, err = svc.resolveMappingPath(&dto.NativeDirectoryMappingRequest{
		Root:         root,
		RelativePath: "doge",
	})
	require.NoError(t, err)
	assert.Equal(t, realRoot, gotRoot)
	assert.Equal(t, "doge", gotRel)
	assert.Equal(t, wantSub, gotFull)

	require.NoError(t, os.MkdirAll(filepath.Join(root, "doge"), 0o755))
	gotRoot, gotRel, gotFull, err = svc.resolveMappingPath(&dto.NativeDirectoryMappingRequest{
		Root:         root,
		RelativePath: "doge",
	})
	require.NoError(t, err)
	assert.Equal(t, realRoot, gotRoot)
	assert.Equal(t, "doge", gotRel)
	assert.Equal(t, wantSub, gotFull)

	// 4. Nested nonexistent relativePath inside the allowed root succeeds.
	gotRoot, gotRel, gotFull, err = svc.resolveMappingPath(&dto.NativeDirectoryMappingRequest{
		Root:         root,
		RelativePath: "nested/deep",
	})
	require.NoError(t, err)
	assert.Equal(t, realRoot, gotRoot)
	assert.Equal(t, "nested/deep", gotRel)
	assert.Equal(t, filepath.Join(realRoot, "nested", "deep"), gotFull)

	// 5. Direct symlink target escaping outside root is rejected.
	_, _, _, err = svc.resolveMappingPath(&dto.NativeDirectoryMappingRequest{
		Root:         root,
		RelativePath: "escape",
	})
	require.Error(t, err)

	// 6. Nonexistent child beneath an escaping symlink ancestor is rejected even when sub does not exist.
	_, _, _, err = svc.resolveMappingPath(&dto.NativeDirectoryMappingRequest{
		Root:         root,
		RelativePath: "escape/sub/deep",
	})
	require.Error(t, err)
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

func TestNativeDirHashContracts(t *testing.T) {
	dir := t.TempDir()
	text := "# 你好 🚀\nLine 2\n"
	notePath := filepath.Join(dir, "你好.md")
	require.NoError(t, os.WriteFile(notePath, []byte(text), 0o644))

	utf16Hash := util.EncodeHash32(text)
	rawHash := util.EncodeHash32Bytes([]byte(text))
	require.NotEqual(t, utf16Hash, rawHash, "emoji/non-BMP chars must distinguish UTF-16 vs UTF-8 hash")

	gotNoteHash, err := nativeDirHashFile(notePath, domain.NativeDirKindNote)
	require.NoError(t, err)
	assert.Equal(t, utf16Hash, gotNoteHash)
	assert.Equal(t, utf16Hash, nativeDirHashBytes([]byte(text), domain.NativeDirKindNote))

	binPath := filepath.Join(dir, "pic.bin")
	binData := []byte{0x00, 0xff, 0x10, 'h', 'e', 'l', 'l', 'o'}
	require.NoError(t, os.WriteFile(binPath, binData, 0o644))
	gotFileHash, err := nativeDirHashFile(binPath, domain.NativeDirKindFile)
	require.NoError(t, err)
	assert.Equal(t, rawFileHash(binPath), gotFileHash)
	assert.Equal(t, util.EncodeHash32Bytes(binData), nativeDirHashBytes(binData, domain.NativeDirKindSetting))
}

func rawFileHash(path string) string {
	h, _ := util.EncodeHash32File(path)
	return h
}

func TestNativeDirExcludeGlobsAndInternalPaths(t *testing.T) {
	assert.True(t, nativeDirInternalExcluded(".git/config", true))
	assert.True(t, nativeDirInternalExcluded(".fns-native-dir/marker.json", true))
	assert.True(t, nativeDirInternalExcluded(".fns_state.json", true))
	assert.True(t, nativeDirInternalExcluded(".fns-native-mirror.json", true))
	assert.True(t, nativeDirInternalExcluded("notes/.note.md.fns-tmp-123", true))
	assert.True(t, nativeDirInternalExcluded(".obsidian/app.json", false))
	assert.False(t, nativeDirInternalExcluded(".obsidian/app.json", true))
	assert.True(t, nativeDirInternalExcluded(".obsidian/workspace.json", true))
	assert.True(t, nativeDirInternalExcluded(".obsidian/workspace-mobile.json", true))

	patterns := []string{"drafts/**", "**/*.tmp", "folder/**/secret.md"}
	assert.True(t, nativeDirExcluded(patterns, "drafts/a.md"))
	assert.True(t, nativeDirExcluded(patterns, "drafts/sub/nested/b.md"))
	assert.True(t, nativeDirExcluded(patterns, "a/b/c.tmp"))
	assert.True(t, nativeDirExcluded(patterns, "folder/secret.md"))
	assert.True(t, nativeDirExcluded(patterns, "folder/x/y/secret.md"))
	assert.False(t, nativeDirExcluded(patterns, "notes/normal.md"))
}

func TestNativeDirPlanFolderAndTypeMismatch(t *testing.T) {
	svc := newNativeDirTestService(&nativeDirStubRepo{})

	// Folder vs file type mismatch.
	m := &domain.NativeDirMapping{ID: 1, Mode: domain.NativeDirModeBidirectional, IncludeNotes: true, IncludeFiles: true, IncludeFolders: true}
	plan, err := svc.buildPlan(
		context.Background(), m,
		map[string]*nativeDirServerEntry{
			"conflict": {Kind: domain.NativeDirKindFolder, Path: "conflict", PathHash: "cf", ID: 1},
		},
		map[string]*nativeDirLocalEntry{
			"conflict": {Path: "conflict", IsDir: false, Hash: "h1", Size: 5},
		},
		map[string]*domain.NativeDirItem{},
	)
	require.NoError(t, err)
	require.Len(t, plan.Actions, 1)
	assert.Equal(t, nativeDirPlanConflict, plan.Actions[0].Action)
	assert.Equal(t, "type_mismatch", plan.Actions[0].Reason)

	// Synced empty folder removed locally -> DeleteServer (unless parent has active children),
	// and folder deletion does not increment plan.Deletions.
	plan2, err := svc.buildPlan(
		context.Background(), m,
		map[string]*nativeDirServerEntry{
			"empty-gone":           {Kind: domain.NativeDirKindFolder, Path: "empty-gone", PathHash: "eg", ID: 2, Revision: "r1"},
			"parent-kept":          {Kind: domain.NativeDirKindFolder, Path: "parent-kept", PathHash: "pk", ID: 3, Revision: "r2"},
			"parent-kept/child.md": {Kind: domain.NativeDirKindNote, Path: "parent-kept/child.md", Hash: "hc", ID: 4},
		},
		map[string]*nativeDirLocalEntry{
			"parent-kept/child.md": {Path: "parent-kept/child.md", Hash: "hc", Size: 2},
		},
		map[string]*domain.NativeDirItem{
			"empty-gone":           {Path: "empty-gone", Kind: domain.NativeDirKindFolder, State: domain.NativeDirItemStateSynced},
			"parent-kept":          {Path: "parent-kept", Kind: domain.NativeDirKindFolder, State: domain.NativeDirItemStateSynced},
			"parent-kept/child.md": {Path: "parent-kept/child.md", Kind: domain.NativeDirKindNote, BaseHash: "hc", State: domain.NativeDirItemStateSynced},
		},
	)
	require.NoError(t, err)
	byPath := map[string]*nativeDirPlanAction{}
	for _, a := range plan2.Actions {
		byPath[a.Path] = a
	}
	assert.Equal(t, nativeDirPlanDeleteServer, byPath["empty-gone"].Action)
	assert.Equal(t, nativeDirPlanMkdir, byPath["parent-kept"].Action)
	assert.Equal(t, 0, plan2.Deletions, "folder deletions must not inflate file deletion guard counts")

	// Adopted LocalOnly empty folder uploads in bidirectional mode.
	dir := t.TempDir()
	emptyLocal := filepath.Join(dir, "new-dir")
	require.NoError(t, os.MkdirAll(emptyLocal, 0o755))
	plan3, err := svc.buildPlan(
		context.Background(), m,
		map[string]*nativeDirServerEntry{
			"tombstone-dir": {Kind: domain.NativeDirKindFolder, Path: "tombstone-dir", Tombstone: true},
		},
		map[string]*nativeDirLocalEntry{
			"new-dir":       {Path: "new-dir", Abs: emptyLocal, IsDir: true},
			"tombstone-dir": {Path: "tombstone-dir", Abs: emptyLocal, IsDir: true},
		},
		map[string]*domain.NativeDirItem{
			"new-dir": {Path: "new-dir", Kind: domain.NativeDirKindFolder, State: domain.NativeDirItemStateLocalOnly},
		},
	)
	require.NoError(t, err)
	byPath = map[string]*nativeDirPlanAction{}
	for _, a := range plan3.Actions {
		byPath[a.Path] = a
	}
	assert.Equal(t, nativeDirPlanUpload, byPath["new-dir"].Action)
	assert.Equal(t, nativeDirPlanRmdir, byPath["tombstone-dir"].Action)
}

func TestNativeDirRmdirDeepFirstOrder(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "a", "b", "c"), 0o755))
	svc := newNativeDirTestService(&nativeDirDeleteItemStubRepo{})
	m := &domain.NativeDirMapping{ID: 1, Path: dir}
	plan := &nativeDirPlan{
		Actions: []*nativeDirPlanAction{
			{Action: nativeDirPlanRmdir, Path: "a", Kind: domain.NativeDirKindFolder},
			{Action: nativeDirPlanRmdir, Path: "a/b", Kind: domain.NativeDirKindFolder},
			{Action: nativeDirPlanRmdir, Path: "a/b/c", Kind: domain.NativeDirKindFolder},
		},
	}
	applied, failures := svc.applyPlan(context.Background(), m, nil, plan)
	require.Empty(t, failures)
	assert.Equal(t, 3, applied)
	_, err := os.Stat(filepath.Join(dir, "a"))
	assert.True(t, os.IsNotExist(err), "deep-first Rmdir ordering must remove nested parent dirs too")
}

type nativeDirDeleteItemStubRepo struct {
	nativeDirStubRepo
	conflict *domain.NativeDirConflict
}

func (r *nativeDirDeleteItemStubRepo) DeleteItem(context.Context, uint64, string) error {
	return nil
}

func (r *nativeDirDeleteItemStubRepo) GetConflict(context.Context, uint64) (*domain.NativeDirConflict, error) {
	return r.conflict, nil
}

func TestNativeDirReadonlyConflictValidationAndMarkerGuard(t *testing.T) {
	dir := t.TempDir()
	repo := &nativeDirDeleteItemStubRepo{
		nativeDirStubRepo: nativeDirStubRepo{
			mapping: &domain.NativeDirMapping{
				ID: 7, UID: 1, VaultID: 2, VaultName: "V", Path: dir,
				Mode: domain.NativeDirModeReadonly, Initialized: true, Enabled: true, Status: domain.NativeDirStatusIdle,
			},
		},
		conflict: &domain.NativeDirConflict{ID: 3, MappingID: 7, Path: "n.md", Kind: domain.NativeDirKindNote, State: domain.NativeDirConflictStateResolved},
	}
	svc := newNativeDirTestService(repo)
	_, err := svc.ResolveConflict(context.Background(), 7, 3, domain.NativeDirConflictActionKeepLocal)
	require.Error(t, err, "already resolved conflicts must be rejected")

	repo.conflict.State = domain.NativeDirConflictStatePending
	_, err = svc.ResolveConflict(context.Background(), 7, 3, domain.NativeDirConflictActionKeepLocal)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "bidirectional")

	// Missing marker pauses initialized mapping.
	err = svc.verifyMountAndMarker(context.Background(), repo.mapping, nil)
	require.Error(t, err)
	assert.Equal(t, domain.NativeDirStatusPaused, repo.mapping.Status)
	assert.Contains(t, repo.mapping.LastError, "mount guard")

	// Valid marker succeeds; mismatched UID/MappingID pauses.
	repo.mapping.Status = domain.NativeDirStatusIdle
	repo.mapping.LastError = ""
	require.NoError(t, writeNativeDirMarker(repo.mapping))
	require.NoError(t, svc.verifyMountAndMarker(context.Background(), repo.mapping, nil))

	badPayload, _ := json.Marshal(&nativeDirMarker{MappingID: 999, UID: 1, VaultID: 2})
	require.NoError(t, os.WriteFile(nativeDirMarkerPath(repo.mapping), badPayload, 0o600))
	err = svc.verifyMountAndMarker(context.Background(), repo.mapping, nil)
	require.Error(t, err)
	assert.Equal(t, domain.NativeDirStatusPaused, repo.mapping.Status)
}

func TestNativeDirInternalStorageOverlapRejected(t *testing.T) {
	t.Chdir(t.TempDir())
	require.NoError(t, os.MkdirAll(filepath.Join("storage", "vault"), 0o755))
	svc := newNativeDirTestService(&nativeDirStubRepo{})
	absStorageVault, err := filepath.Abs(filepath.Join("storage", "vault"))
	require.NoError(t, err)
	if real, evalErr := filepath.EvalSymlinks(absStorageVault); evalErr == nil {
		absStorageVault = real
	}
	err = svc.checkInternalStorageOverlap(absStorageVault)
	require.Error(t, err)
	assert.True(t, errors.Is(err, code.ErrorNativeDirPathNotAllowed))
	_ = dto.SyncConflictReasonBothModified
}
