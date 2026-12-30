package service_test

import (
	"context"
	"strings"
	"testing"

	"github.com/haierkeys/fast-note-sync-service/internal/domain"
	domainmocks "github.com/haierkeys/fast-note-sync-service/internal/domain/mocks"
	servicemocks "github.com/haierkeys/fast-note-sync-service/internal/service/mocks"
	pkgdiff "github.com/haierkeys/fast-note-sync-service/pkg/diff"
	"github.com/haierkeys/fast-note-sync-service/pkg/util"
	"github.com/sergi/go-diff/diffmatchpatch"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func TestNoteHistoryProcessDelayStoresPatchBase(t *testing.T) {
	notes := new(domainmocks.MockNoteRepository)
	history := new(domainmocks.MockNoteHistoryRepository)
	n := &domain.Note{ID: 7, ContentLastSnapshot: "ba\xffse", ContentLastSnapshotHash: "old", Content: "next", ContentHash: util.EncodeHash32("next")}
	const uid int64 = 1
	notes.On("GetByID", mock.Anything, n.ID, uid).Return(n, nil)
	history.On("GetLatestVersion", mock.Anything, n.ID, uid).Return(int64(0), nil)
	history.On("Create", mock.Anything, mock.Anything, uid).Run(func(args mock.Arguments) {
		h := args.Get(1).(*domain.NoteHistory)
		require.Equal(t, "base", h.Content)
		require.Equal(t, util.EncodeHash32(h.Content), h.ContentHash)
		dmp := diffmatchpatch.New()
		patches, err := dmp.PatchFromText(h.DiffPatch)
		require.NoError(t, err)
		body, _ := dmp.PatchApply(patches, h.Content)
		require.Equal(t, n.Content, body)
	}).Return(&domain.NoteHistory{ID: 1}, nil)
	notes.On("UpdateSnapshot", mock.Anything, n.Content, n.ContentHash, int64(1), n.ID, uid).Return(nil)
	require.NoError(t, newHistorySvcForProcessDelay(notes, history).ProcessDelay(context.Background(), n.ID, uid))
	history.AssertExpectations(t)
}

func TestNoteHistoryMergeBaseDoesNotApplyPatch(t *testing.T) {
	row := &domain.NoteHistory{ID: 42, NoteID: 7, Content: "base", ContentHash: "h", DiffPatch: "broken patch"}
	history := new(domainmocks.MockNoteHistoryRepository)
	history.On("GetByNoteIDAndHash", mock.Anything, row.NoteID, row.ContentHash, int64(1)).Return(row, nil)
	svc := newRestoreVaultTestService(nil, history, new(domainmocks.MockNoteRepository))
	base, err := svc.GetByNoteIDAndHash(context.Background(), 1, row.NoteID, row.ContentHash)
	require.NoError(t, err)
	require.NotNil(t, base)
	require.Equal(t, row.Content, base.Content)
	require.Empty(t, base.Diffs)
}

func TestNoteHistoryRestoreRejectsInvalidPatch(t *testing.T) {
	// 第一处变更能应用，第二处的上下文和原文都已损坏。
	dmp := diffmatchpatch.New()
	gap := strings.Repeat("-", 90)
	before := "first change" + gap + "second change"
	after := "FIRST change" + gap + "SECOND change"
	patch := pkgdiff.PatchText(dmp, before, dmp.DiffMain(before, after, false))
	partial := before[:40] + strings.Repeat("!", len(before)-40)
	parsed, err := dmp.PatchFromText(patch)
	require.NoError(t, err)
	_, statuses := dmp.PatchApply(parsed, partial)
	require.Equal(t, []bool{true, false}, statuses)

	for _, tc := range []struct{ name, snapshot, patch string }{
		{"malformed", before, "broken patch"},
		{"partial", partial, patch},
		{"mismatch", strings.Repeat("x", len(before)), patch},
		{"invalid encoding", "\xff", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			const uid int64 = 1
			vault := new(servicemocks.MockVaultService)
			vault.On("MustGetID", mock.Anything, uid, "v").Return(int64(3), nil)
			notes := new(domainmocks.MockNoteRepository)
			history := new(domainmocks.MockNoteHistoryRepository)
			note := &domain.Note{ID: 7, VaultID: 3, Content: "unchanged", Size: 9}
			original := *note
			row := &domain.NoteHistory{ID: 42, VaultID: 3, NoteID: 7, Content: tc.snapshot, DiffPatch: tc.patch}
			history.On("GetByID", mock.Anything, row.ID, uid).Return(row, nil)
			notes.On("GetByID", mock.Anything, note.ID, uid).Return(note, nil)
			svc := newRestoreVaultTestService(vault, history, notes)
			detail, err := svc.Get(ctx, uid, row.ID)
			require.Error(t, err)
			require.Nil(t, detail)
			result, err := svc.RestoreFromHistory(ctx, uid, row.ID, "v")
			require.Error(t, err)
			require.Nil(t, result)
			require.Equal(t, original, *note)
			notes.AssertNumberOfCalls(t, "Update", 0)
			history.AssertNumberOfCalls(t, "Create", 0)
		})
	}
}
