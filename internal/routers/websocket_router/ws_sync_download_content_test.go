package websocket_router

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/haierkeys/fast-note-sync-service/internal/app"
	"github.com/haierkeys/fast-note-sync-service/internal/dto"
	pkgapp "github.com/haierkeys/fast-note-sync-service/pkg/app"
	"github.com/haierkeys/fast-note-sync-service/pkg/code"
	"github.com/haierkeys/fast-note-sync-service/pkg/util"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
)

func TestSyncDownloadOnlyConfirmedEntryReturnsEmptyTerminalPage(t *testing.T) {
	a := app.NewTestApp(&app.Services{})
	c, frames := newSyncDeletePeer(t, a)
	other, otherFrames := newSyncDeletePeer(t, a)
	for kind, ack := range map[string]func(*pkgapp.WebsocketClient, *pkgapp.WebSocketMessage){
		"note": NewNoteWSHandler(a).NoteSyncPageAck, "file": NewFileWSHandler(a).FileSyncPageAck,
		"folder": NewFolderWSHandler(a).FolderSyncPageAck, "setting": NewSettingWSHandler(a).SettingSyncPageAck,
	} {
		t.Run(kind, func(t *testing.T) {
			action, ok := pageActionForType(kind)
			require.True(t, ok)
			request := func(vault string) *pkgapp.WebSocketMessage {
				data, err := json.Marshal(dto.SyncPageAckRequest{Context: t.Name(), Vault: vault, PageIndex: 0})
				require.NoError(t, err)
				return &pkgapp.WebSocketMessage{Data: data}
			}
			entry := newTestDownloadEntry(t.Name(), 1, 1)
			entry.TypeName, entry.ConnDone, entry.SentPage = kind, connDone(c), 1
			ack(c, request(entry.Vault))
			require.Equal(t, float64(code.ErrorInvalidParams.Code()), syncDeleteMessage(t, frames, action+"Ack")["code"])
			syncDownloadStore(c.User.UID, t.Name(), kind, entry)
			t.Cleanup(func() { syncDownloadDelete(c.User.UID, t.Name(), kind) })
			ack(c, request("another-vault"))
			require.Equal(t, float64(code.ErrorInvalidParams.Code()), syncDeleteMessage(t, frames, action+"Ack")["code"])
			ack(other, request(entry.Vault))
			require.Equal(t, float64(code.ErrorInvalidParams.Code()), syncDeleteMessage(t, otherFrames, action+"Ack")["code"])
			require.Zero(t, entry.AckedPage)
			ack(c, request(entry.Vault))
			require.Nil(t, entry.MessageQueue)
			ack(c, request(entry.Vault))
			page := syncDeleteMessage(t, frames, action)["data"].(map[string]any)
			require.Equal(t, true, page["isLast"])
			require.Equal(t, float64(0), page["totalCount"])
		})
	}
}

// 使用进程内管道检查真正发送的正文；未确认末页不能把回填的正文留在可重传队列。
func TestSyncDownloadNoteBodyIsPageLocal(t *testing.T) {
	c, frames := newSyncDeletePeer(t, app.NewTestApp(&app.Services{}))
	entry := newTestDownloadEntry(t.Name(), 1, 2)
	const body = "笔记原文"
	entry.MessageQueue[0] = dto.WSQueuedMessage{
		Action: NoteSyncModify, Context: entry.Context, NoteID: 9,
		Data: dto.NoteSyncModifyMessage{Path: "a.md", ContentHash: util.EncodeHash32(body)},
	}
	current := &dto.NoteDTO{ID: 9, Path: "a.md", Content: body, ContentHash: util.EncodeHash32(body), Revision: "v1"}
	var readErr error
	entry.FillContent = func(context.Context, int64) (*dto.NoteDTO, error) { return current, readErr }
	pull := func() { handlePageAck(c, entry, -1, "note", zap.NewNop(), "test") }
	checkPage := func(action string) map[string]any {
		pull()
		page := syncDeleteMessage(t, frames, NoteSyncPage)
		require.Equal(t, true, page["data"].(map[string]any)["isLast"])
		require.Empty(t, entry.MessageQueue[0].Data.(dto.NoteSyncModifyMessage).Content)
		return syncDeleteMessage(t, frames, action)["data"].(map[string]any)
	}
	checkError := func() {
		pull()
		res := syncDeleteMessage(t, frames, NoteSyncPageAck)
		require.Equal(t, float64(code.ErrorNoteGetFailed.Code()), res["code"])
		require.Zero(t, entry.SentPage)
	}
	require.Equal(t, body, checkPage(NoteSyncModify)["content"])
	readErr = errors.New("read failed")
	checkError()
	readErr = nil
	current.Content = "后来编辑过的正文"
	checkError() // 文件和当前数据库行还未对齐。
	current.ContentHash, current.Revision, current.Mtime = util.EncodeHash32(current.Content), "v2", 123
	msg := checkPage(NoteSyncModify)
	require.Equal(t, current.Content, msg["content"])
	require.Equal(t, current.ContentHash, msg["contentHash"])
	require.Equal(t, "v2", msg["revision"])
	require.Equal(t, float64(123), msg["mtime"])
	current.Action, current.Revision, current.Content = "delete", "v3", ""
	require.Equal(t, "v3", checkPage(NoteSyncDelete)["revision"])
	current.Path = "other.md"
	checkError()
}
