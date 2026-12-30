package service_test

import (
	"context"
	"testing"

	"github.com/haierkeys/fast-note-sync-service/internal/dao"
	"github.com/haierkeys/fast-note-sync-service/internal/domain"
	"github.com/haierkeys/fast-note-sync-service/internal/service"
	servicemocks "github.com/haierkeys/fast-note-sync-service/internal/service/mocks"
	"github.com/haierkeys/fast-note-sync-service/pkg/util"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
)

// 通过临时库生成一次清空正文的历史，再从该历史恢复，核对落盘、版本和续扫结果。
func TestNoteHistoryRestoreEmptySnapshotRoundTrip(t *testing.T) {
	ctx := context.Background()
	const uid int64 = 1
	notes, _, _, repo, _, _, db, _ := collisionServicesWithDAO(t)
	history := dao.NewNoteHistoryRepository(db)
	vault := new(servicemocks.MockVaultService)
	vault.On("MustGetID", mock.Anything, uid, "v").Return(int64(1), nil)
	folder := new(servicemocks.MockFolderService)
	folder.On("SyncResourceFID", mock.Anything, uid, int64(1), mock.Anything, mock.Anything).Return(nil)
	index := new(servicemocks.MockNoteService)
	index.On("CountSizeSum", mock.Anything, int64(1), uid).Return(nil)
	index.On("UpdateNoteLinks", mock.Anything, mock.Anything, "", int64(1), uid)
	index.On("UpdateNoteTags", mock.Anything, mock.Anything, "", int64(1), uid)
	svc := service.NewNoteHistoryService(history, repo, nil, vault, folder, index, nil, nil, zap.NewNop(), nil)
	const path = "empty.md"
	n, err := repo.Create(ctx, &domain.Note{VaultID: 1, Path: path, PathHash: util.EncodeHash32(path), Action: domain.NoteActionCreate, Content: "start", ContentHash: util.EncodeHash32("start"), Size: 5}, uid)
	require.NoError(t, err)
	require.NoError(t, svc.ProcessDelay(ctx, n.ID, uid))
	change := func(body string) {
		t.Helper()
		current, err := repo.GetByID(ctx, n.ID, uid)
		require.NoError(t, err)
		current.Content, current.ContentHash, current.Size = body, util.EncodeHash32(body), int64(len(body))
		current.Action = domain.NoteActionModify
		_, err = repo.Update(ctx, current, uid)
		require.NoError(t, err)
		require.NoError(t, svc.ProcessDelay(ctx, n.ID, uid))
	}
	change("")
	change("later")
	rows, count, err := history.ListByNoteID(ctx, n.ID, 1, 10, uid)
	require.NoError(t, err)
	require.Equal(t, int64(3), count)
	require.Len(t, rows, 3)
	require.Equal(t, int64(2), rows[1].Version)
	_, err = svc.RestoreFromHistory(ctx, uid, rows[1].ID, "v")
	require.NoError(t, err)
	restored, err := repo.GetByID(ctx, n.ID, uid)
	require.NoError(t, err)
	require.Empty(t, restored.Content)
	require.Zero(t, restored.Size)
	require.Zero(t, restored.ContentPurged)
	require.Equal(t, util.EncodeHash32(""), restored.ContentHash)
	require.Equal(t, restored.ContentHash, restored.ContentLastSnapshotHash)
	require.Equal(t, int64(4), restored.Version)
	pending, err := notes.ListNeedSnapshot(ctx, uid)
	require.NoError(t, err)
	require.Empty(t, pending)
}
