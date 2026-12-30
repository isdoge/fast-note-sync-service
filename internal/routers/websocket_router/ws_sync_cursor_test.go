package websocket_router

import (
	"testing"
	"time"

	"github.com/haierkeys/fast-note-sync-service/internal/dto"
	svcmocks "github.com/haierkeys/fast-note-sync-service/internal/service/mocks"
	"github.com/haierkeys/fast-note-sync-service/internal/synccursor"
	pkgapp "github.com/haierkeys/fast-note-sync-service/pkg/app"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

// 第 30 项：同步游标读写保护。普通与基线共 8 个同步入口的 syncStartTime 都必须取
// synccursor.BeforeRead(uid)，而不是裸 timex.Now()。本进程有在途写时水位被压到写开始之前，
// 下轮严格 > 查询才能读到“已取时间戳但晚提交”的行；无在途写时水位为 now-1，
// 把边界整毫秒纳入，与取样同一毫秒提交的行不会被严格 > 跳过。

// lastTimeFromEnd 从 End 消息里取出 data.lastTime。
func lastTimeFromEnd(t *testing.T, messages <-chan string, action string) int64 {
	t.Helper()
	end := syncDeleteMessage(t, messages, action)
	raw, ok := end["data"].(map[string]any)["lastTime"].(float64)
	require.True(t, ok, "%s 缺少 data.lastTime", action)
	return int64(raw)
}

// syncCursorEntryCase 描述一个同步入口：名字、End 动作、服务桩期望、入口调用。
type syncCursorEntryCase struct {
	name string
	end  string
	stub func(n *svcmocks.MockNoteService, f *svcmocks.MockFileService, d *svcmocks.MockFolderService, s *svcmocks.MockSettingService)
	call func(nh *NoteWSHandler, fh *FileWSHandler, sh *SettingWSHandler, dh *FolderWSHandler, c *pkgapp.WebsocketClient)
}

func syncCursorCases() []syncCursorEntryCase {
	const ctxName = "synccursor"
	empty := func(n *svcmocks.MockNoteService, f *svcmocks.MockFileService, d *svcmocks.MockFolderService, s *svcmocks.MockSettingService) {
		n.On("ListByLastTime", mock.Anything, int64(1), mock.Anything).Return([]*dto.NoteDTO{}, nil).Maybe()
		f.On("ListByLastTime", mock.Anything, int64(1), mock.Anything).Return([]*dto.FileDTO{}, nil).Maybe()
		d.On("ListByUpdatedTimestamp", mock.Anything, int64(1), "v", mock.Anything).Return([]*dto.FolderDTO{}, nil).Maybe()
		s.On("Sync", mock.Anything, int64(1), mock.Anything).Return([]*dto.SettingDTO{}, nil).Maybe()
		n.On("GetPathsMetaBatch", mock.Anything, int64(1), "v", mock.Anything).Return(map[string]*dto.NoteDTO{}, nil).Maybe()
		f.On("GetPathsMetaBatch", mock.Anything, int64(1), "v", mock.Anything).Return(map[string]*dto.FileDTO{}, nil).Maybe()
		d.On("GetPathsMetaBatch", mock.Anything, int64(1), "v", mock.Anything).Return(map[string]*dto.FolderDTO{}, nil).Maybe()
		s.On("GetByPathHashesMetaBatch", mock.Anything, int64(1), "v", mock.Anything).Return(map[string]*dto.SettingDTO{}, nil).Maybe()
	}
	return []syncCursorEntryCase{
		{
			name: "note", end: string(NoteSyncEnd), stub: empty,
			call: func(nh *NoteWSHandler, _ *FileWSHandler, _ *SettingWSHandler, _ *FolderWSHandler, c *pkgapp.WebsocketClient) {
				nh.doNoteSync(c, &dto.NoteSyncRequest{Vault: "v", Context: ctxName})
			},
		},
		{
			name: "file", end: string(FileSyncEnd), stub: empty,
			call: func(_ *NoteWSHandler, fh *FileWSHandler, _ *SettingWSHandler, _ *FolderWSHandler, c *pkgapp.WebsocketClient) {
				fh.doFileSync(c, &dto.FileSyncRequest{Vault: "v", Context: ctxName})
			},
		},
		{
			name: "setting", end: string(SettingSyncEnd), stub: empty,
			call: func(_ *NoteWSHandler, _ *FileWSHandler, sh *SettingWSHandler, _ *FolderWSHandler, c *pkgapp.WebsocketClient) {
				sh.doSettingSync(c, &dto.SettingSyncRequest{Vault: "v", Context: ctxName})
			},
		},
		{
			name: "folder", end: string(FolderSyncEnd), stub: empty,
			call: func(_ *NoteWSHandler, _ *FileWSHandler, _ *SettingWSHandler, dh *FolderWSHandler, c *pkgapp.WebsocketClient) {
				dh.doFolderSync(c, &dto.FolderSyncRequest{Vault: "v", Context: ctxName})
			},
		},
		{
			name: "note-baseline", end: string(NoteSyncEnd), stub: empty,
			call: func(nh *NoteWSHandler, _ *FileWSHandler, _ *SettingWSHandler, _ *FolderWSHandler, c *pkgapp.WebsocketClient) {
				nh.doNoteSyncBaseline(c, &dto.NoteSyncRequest{Vault: "v", Context: ctxName})
			},
		},
		{
			name: "file-baseline", end: string(FileSyncEnd), stub: empty,
			call: func(_ *NoteWSHandler, fh *FileWSHandler, _ *SettingWSHandler, _ *FolderWSHandler, c *pkgapp.WebsocketClient) {
				fh.doFileSyncBaseline(c, &dto.FileSyncRequest{Vault: "v", Context: ctxName})
			},
		},
		{
			name: "setting-baseline", end: string(SettingSyncEnd), stub: empty,
			call: func(_ *NoteWSHandler, _ *FileWSHandler, sh *SettingWSHandler, _ *FolderWSHandler, c *pkgapp.WebsocketClient) {
				sh.doSettingSyncBaseline(c, &dto.SettingSyncRequest{Vault: "v", Context: ctxName})
			},
		},
		{
			name: "folder-baseline", end: string(FolderSyncEnd), stub: empty,
			call: func(_ *NoteWSHandler, _ *FileWSHandler, _ *SettingWSHandler, dh *FolderWSHandler, c *pkgapp.WebsocketClient) {
				dh.doFolderSyncBaseline(c, &dto.FolderSyncRequest{Vault: "v", Context: ctxName})
			},
		},
	}
}

// runSyncCursorEntry 执行一个入口（peer 已协商基线版本，普通入口同样可用），返回 End 的 lastTime。
func runSyncCursorEntry(t *testing.T, e syncCursorEntryCase) int64 {
	t.Helper()
	n, f, d, s := newJunkWSMocks()
	e.stub(n, f, d, s)
	testApp := newJunkWSApp(false, n, f, d, s)
	testApp.Config().App.SyncDownChunkNum = 10
	c, messages := baselineNotePeer(t, testApp)
	t.Cleanup(func() {
		syncDownloadDelete(1, t.Name(), "note")
		syncDownloadDelete(1, t.Name(), "file")
		syncDownloadDelete(1, t.Name(), "setting")
		syncDownloadDelete(1, t.Name(), "folder")
	})
	e.call(NewNoteWSHandler(testApp), NewFileWSHandler(testApp), NewSettingWSHandler(testApp), NewFolderWSHandler(testApp), c)
	return lastTimeFromEnd(t, messages, e.end)
}

// 无在途写时，8 个入口的水位都落在 [now-1, now'-1]：边界整毫秒被纳入。
func TestSyncCursorEntries_NoWriterUsesNowMinusOne(t *testing.T) {
	for _, e := range syncCursorCases() {
		t.Run(e.name, func(t *testing.T) {
			before := time.Now().UnixMilli()
			got := runSyncCursorEntry(t, e)
			after := time.Now().UnixMilli()
			require.GreaterOrEqual(t, got, before-1, "%s lastTime=%d 过早", e.name, got)
			require.LessOrEqual(t, got, after-1, "%s lastTime=%d 不应晚于 now-1", e.name, got)
		})
	}
}

// 有在途写时，8 个入口的水位都被压到写开始之前，而不是取当前时间。
func TestSyncCursorEntries_ActiveWriterPinsLastTime(t *testing.T) {
	for _, e := range syncCursorCases() {
		t.Run(e.name, func(t *testing.T) {
			done := synccursor.BeginWrite(1)
			defer done()
			time.Sleep(3 * time.Millisecond)

			got := runSyncCursorEntry(t, e)
			now := time.Now().UnixMilli()
			require.LessOrEqual(t, got, now-3, "%s lastTime=%d 应被在途写压低（now=%d）", e.name, got, now)
		})
	}
}

// 读写隔离：uid=2 的在途写不影响 uid=1 的入口水位。
func TestSyncCursorEntries_OtherUIDWriterDoesNotPin(t *testing.T) {
	e := syncCursorCases()[0]
	done := synccursor.BeginWrite(2)
	defer done()
	time.Sleep(3 * time.Millisecond)

	before := time.Now().UnixMilli()
	got := runSyncCursorEntry(t, e)
	after := time.Now().UnixMilli()
	require.GreaterOrEqual(t, got, before-1, "uid=2 的在途写不应压低 uid=1 水位，got=%d", got)
	require.LessOrEqual(t, got, after-1)
}
