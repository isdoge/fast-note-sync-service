package api_router

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"github.com/haierkeys/fast-note-sync-service/internal/dto"
	svcmocks "github.com/haierkeys/fast-note-sync-service/internal/service/mocks"
	"github.com/haierkeys/fast-note-sync-service/pkg/code"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

type mirrorInventoryResponse struct {
	Code int `json:"code"`
	Data struct {
		Mirror         int    `json:"mirror"`
		Vault          string `json:"vault"`
		Kind           string `json:"kind"`
		IncludeDeleted bool   `json:"includeDeleted"`
		Items          []struct {
			Path        string `json:"path"`
			Revision    string `json:"revision"`
			ContentHash string `json:"contentHash"`
			Size        int64  `json:"size"`
			Deleted     bool   `json:"deleted"`
		} `json:"items"`
	} `json:"data"`
}

func decodeMirrorResponse(t *testing.T, body []byte) mirrorInventoryResponse {
	t.Helper()
	var resp mirrorInventoryResponse
	require.NoError(t, json.Unmarshal(body, &resp))
	return resp
}

func TestNoteHandler_List_MirrorInventory(t *testing.T) {
	rows := []*dto.NoteDTO{
		{Path: "notes/hello.md", Revision: "rev-1", ContentHash: "h1", Size: 0, Action: "modify"},
		{Path: "日记/测试.md", Revision: "rev-2", ContentHash: "h2", Size: 200, Action: "modify"},
		{Path: "📝/😀-note.md", Revision: "rev-3", ContentHash: "h3", Size: 300, Action: "modify"},
		{Path: "deleted.md", Revision: "rev-d", ContentHash: "hd", Size: 400, Action: "delete"},
	}

	t.Run("full inventory uses lastTime -1 and drops tombstones by default", func(t *testing.T) {
		mockNoteSvc := new(svcmocks.MockNoteService)
		var captured *dto.NoteSyncRequest
		mockNoteSvc.On("ListByLastTime", mock.Anything, int64(1), mock.AnythingOfType("*dto.NoteSyncRequest")).
			Run(func(args mock.Arguments) { captured = args.Get(2).(*dto.NoteSyncRequest) }).
			Return(rows, nil).Once()
		handler := newTestNoteHandler(mockNoteSvc, nil)

		c, w := newNoteTestContext("GET", "/api/notes?vault=main&mirror=1", "", 1)
		handler.List(c)

		require.Equal(t, http.StatusOK, w.Code)
		assert.Equal(t, "no-store", w.Header().Get("Cache-Control"))
		resp := decodeMirrorResponse(t, w.Body.Bytes())
		require.Equal(t, code.Success.Code(), resp.Code)
		require.NotNil(t, captured)
		assert.Equal(t, mirrorInventoryLastTime, captured.LastTime, "updated_timestamp=0 legacy rows require lastTime=-1")
		assert.Equal(t, "main", captured.Vault)
		assert.Equal(t, 1, resp.Data.Mirror)
		assert.Equal(t, "main", resp.Data.Vault)
		assert.Equal(t, dto.SyncConflictKindNote, resp.Data.Kind)
		assert.False(t, resp.Data.IncludeDeleted)
		require.Len(t, resp.Data.Items, 3)
		for _, item := range resp.Data.Items {
			assert.NotEmpty(t, item.Revision)
			assert.False(t, item.Deleted)
		}
	})

	t.Run("zero size and contentHash are actually serialized", func(t *testing.T) {
		mockNoteSvc := new(svcmocks.MockNoteService)
		mockNoteSvc.On("ListByLastTime", mock.Anything, int64(1), mock.AnythingOfType("*dto.NoteSyncRequest")).
			Return(rows[:1], nil).Once()
		handler := newTestNoteHandler(mockNoteSvc, nil)

		c, w := newNoteTestContext("GET", "/api/notes?vault=main&mirror=1", "", 1)
		handler.List(c)

		var raw struct {
			Data struct {
				Items []map[string]interface{} `json:"items"`
			} `json:"data"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &raw))
		require.Len(t, raw.Data.Items, 1)
		item := raw.Data.Items[0]
		_, hasSize := item["size"]
		_, hasHash := item["contentHash"]
		assert.True(t, hasSize, "zero size must still be present")
		assert.True(t, hasHash, "contentHash must be present")
		assert.Equal(t, float64(0), item["size"])
		assert.Equal(t, "h1", item["contentHash"])
	})

	t.Run("buckets filter matches UTF-16 FNV-1a", func(t *testing.T) {
		mockNoteSvc := new(svcmocks.MockNoteService)
		mockNoteSvc.On("ListByLastTime", mock.Anything, int64(1), mock.AnythingOfType("*dto.NoteSyncRequest")).
			Return(rows, nil).Once()
		handler := newTestNoteHandler(mockNoteSvc, nil)

		c, w := newNoteTestContext("GET", "/api/notes?vault=main&mirror=1&buckets=50,13", "", 1)
		handler.List(c)

		resp := decodeMirrorResponse(t, w.Body.Bytes())
		require.Equal(t, code.Success.Code(), resp.Code)
		require.Len(t, resp.Data.Items, 2)
		assert.Equal(t, "日记/测试.md", resp.Data.Items[0].Path)
		assert.Equal(t, "📝/😀-note.md", resp.Data.Items[1].Path)
	})

	t.Run("includeDeleted accepts 1 and true with top-level flag and tombstones", func(t *testing.T) {
		for _, raw := range []string{"1", "true"} {
			mockNoteSvc := new(svcmocks.MockNoteService)
			mockNoteSvc.On("ListByLastTime", mock.Anything, int64(1), mock.AnythingOfType("*dto.NoteSyncRequest")).
				Return(rows, nil).Once()
			handler := newTestNoteHandler(mockNoteSvc, nil)

			c, w := newNoteTestContext("GET", "/api/notes?vault=main&mirror=1&includeDeleted="+raw, "", 1)
			handler.List(c)

			resp := decodeMirrorResponse(t, w.Body.Bytes())
			require.Equal(t, code.Success.Code(), resp.Code)
			assert.True(t, resp.Data.IncludeDeleted, "includeDeleted=%s must set data.includeDeleted", raw)
			require.Len(t, resp.Data.Items, 4)
			last := resp.Data.Items[len(resp.Data.Items)-1]
			assert.Equal(t, "deleted.md", last.Path)
			assert.Equal(t, "rev-d", last.Revision)
			assert.True(t, last.Deleted)
		}
	})

	t.Run("row missing revision rejects whole manifest", func(t *testing.T) {
		mockNoteSvc := new(svcmocks.MockNoteService)
		mockNoteSvc.On("ListByLastTime", mock.Anything, int64(1), mock.AnythingOfType("*dto.NoteSyncRequest")).
			Return([]*dto.NoteDTO{{Path: "legacy.md", Revision: ""}}, nil).Once()
		handler := newTestNoteHandler(mockNoteSvc, nil)

		c, w := newNoteTestContext("GET", "/api/notes?vault=main&mirror=1", "", 1)
		handler.List(c)

		assertResponseCode(t, w, code.ErrorNoteListFailed.Code())
	})

	t.Run("invalid params rejected before service call", func(t *testing.T) {
		for _, query := range []string{"mirror=1&buckets=64", "mirror=1&buckets=1,,2", "mirror=1&includeDeleted=yes"} {
			mockNoteSvc := new(svcmocks.MockNoteService)
			handler := newTestNoteHandler(mockNoteSvc, nil)

			c, w := newNoteTestContext("GET", "/api/notes?vault=main&"+query, "", 1)
			handler.List(c)

			assertResponseCode(t, w, code.ErrorInvalidParams.Code())
			mockNoteSvc.AssertNotCalled(t, "ListByLastTime", mock.Anything, mock.Anything, mock.Anything)
		}
	})
}

func TestFileHandler_List_MirrorInventory(t *testing.T) {
	rows := []*dto.FileDTO{
		{Path: "assets/photo 2026.jpg", Revision: "frev-1", ContentHash: "f1", Size: 1024, Action: "modify"},
		{Path: "folder/👨‍👩‍👧‍👦/test.png", Revision: "frev-2", ContentHash: "f2", Size: 0, Action: "modify"},
		{Path: "gone.bin", Revision: "frev-3", ContentHash: "f3", Size: 128, Action: "delete"},
	}

	t.Run("buckets filter and zero size serialized", func(t *testing.T) {
		mockFileSvc := new(svcmocks.MockFileService)
		var captured *dto.FileSyncRequest
		mockFileSvc.On("ListByLastTime", mock.Anything, int64(1), mock.AnythingOfType("*dto.FileSyncRequest")).
			Run(func(args mock.Arguments) { captured = args.Get(2).(*dto.FileSyncRequest) }).
			Return(rows, nil).Once()
		handler := newTestFileHandler(mockFileSvc)

		c, w := newFileTestContext("GET", "/api/files?vault=main&mirror=1&buckets=28,49", "", 1)
		handler.List(c)

		require.Equal(t, http.StatusOK, w.Code)
		assert.Equal(t, "no-store", w.Header().Get("Cache-Control"))
		resp := decodeMirrorResponse(t, w.Body.Bytes())
		require.Equal(t, code.Success.Code(), resp.Code)
		require.NotNil(t, captured)
		assert.Equal(t, mirrorInventoryLastTime, captured.LastTime)
		assert.Equal(t, dto.SyncConflictKindFile, resp.Data.Kind)
		require.Len(t, resp.Data.Items, 2)
		assert.Equal(t, "folder/👨‍👩‍👧‍👦/test.png", resp.Data.Items[1].Path)
		assert.Equal(t, int64(0), resp.Data.Items[1].Size)
		assert.Equal(t, "f2", resp.Data.Items[1].ContentHash)
		assert.NotEmpty(t, resp.Data.Items[1].Revision)
	})

	t.Run("includeDeleted false drops tombstones", func(t *testing.T) {
		mockFileSvc := new(svcmocks.MockFileService)
		mockFileSvc.On("ListByLastTime", mock.Anything, int64(1), mock.AnythingOfType("*dto.FileSyncRequest")).
			Return(rows, nil).Once()
		handler := newTestFileHandler(mockFileSvc)

		c, w := newFileTestContext("GET", "/api/files?vault=main&mirror=1", "", 1)
		handler.List(c)

		resp := decodeMirrorResponse(t, w.Body.Bytes())
		require.Equal(t, code.Success.Code(), resp.Code)
		require.Len(t, resp.Data.Items, 2)
		assert.False(t, resp.Data.IncludeDeleted)
	})

	t.Run("includeDeleted=true returns tombstone with deleted flag", func(t *testing.T) {
		mockFileSvc := new(svcmocks.MockFileService)
		mockFileSvc.On("ListByLastTime", mock.Anything, int64(1), mock.AnythingOfType("*dto.FileSyncRequest")).
			Return(rows, nil).Once()
		handler := newTestFileHandler(mockFileSvc)

		c, w := newFileTestContext("GET", "/api/files?vault=main&mirror=1&includeDeleted=true", "", 1)
		handler.List(c)

		resp := decodeMirrorResponse(t, w.Body.Bytes())
		require.Equal(t, code.Success.Code(), resp.Code)
		assert.True(t, resp.Data.IncludeDeleted)
		require.Len(t, resp.Data.Items, 3)
		assert.True(t, resp.Data.Items[2].Deleted)
		assert.Equal(t, "frev-3", resp.Data.Items[2].Revision)
	})

	t.Run("row missing revision rejects whole manifest", func(t *testing.T) {
		mockFileSvc := new(svcmocks.MockFileService)
		mockFileSvc.On("ListByLastTime", mock.Anything, int64(1), mock.AnythingOfType("*dto.FileSyncRequest")).
			Return([]*dto.FileDTO{{Path: "legacy.png", Revision: ""}}, nil).Once()
		handler := newTestFileHandler(mockFileSvc)

		c, w := newFileTestContext("GET", "/api/files?vault=main&mirror=1", "", 1)
		handler.List(c)

		assertResponseCode(t, w, code.ErrorFileListFailed.Code())
	})

	t.Run("invalid buckets rejected before service call", func(t *testing.T) {
		mockFileSvc := new(svcmocks.MockFileService)
		handler := newTestFileHandler(mockFileSvc)

		c, w := newFileTestContext("GET", "/api/files?vault=main&mirror=1&buckets=abc", "", 1)
		handler.List(c)

		assertResponseCode(t, w, code.ErrorInvalidParams.Code())
		mockFileSvc.AssertNotCalled(t, "ListByLastTime", mock.Anything, mock.Anything, mock.Anything)
	})
}

func TestFolderHandler_List_MirrorInventory(t *testing.T) {
	rows := []*dto.FolderDTO{
		{Path: "日记", Revision: "drev-1", Action: "modify"},
		{Path: "deletedFolder", Revision: "drev-2", Action: "delete"},
	}

	t.Run("folder items omit contentHash and size", func(t *testing.T) {
		mockSvc := new(svcmocks.MockFolderService)
		var capturedVault string
		var capturedLastTime int64
		mockSvc.On("ListByUpdatedTimestamp", mock.Anything, int64(1), "main", int64(mirrorInventoryLastTime)).
			Run(func(args mock.Arguments) {
				capturedVault = args.Get(2).(string)
				capturedLastTime = args.Get(3).(int64)
			}).
			Return(rows, nil).Once()
		handler := newTestFolderHandler(mockSvc)

		c, w := newFolderTestContext("GET", "/api/folders?vault=main&mirror=1", "", 1)
		handler.List(c)

		require.Equal(t, http.StatusOK, w.Code)
		assert.Equal(t, "no-store", w.Header().Get("Cache-Control"))
		assert.Equal(t, "main", capturedVault)
		assert.Equal(t, mirrorInventoryLastTime, capturedLastTime)
		resp := decodeMirrorResponse(t, w.Body.Bytes())
		require.Equal(t, code.Success.Code(), resp.Code)
		assert.Equal(t, dto.SyncConflictKindFolder, resp.Data.Kind)
		require.Len(t, resp.Data.Items, 1)

		var raw struct {
			Data struct {
				Items []map[string]interface{} `json:"items"`
			} `json:"data"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &raw))
		item := raw.Data.Items[0]
		_, hasHash := item["contentHash"]
		_, hasSize := item["size"]
		_, hasRev := item["revision"]
		assert.False(t, hasHash, "folder items must omit contentHash")
		assert.False(t, hasSize, "folder items must omit size")
		assert.True(t, hasRev, "folder items must carry revision")
	})

	t.Run("buckets filter applies to folder paths", func(t *testing.T) {
		mockSvc := new(svcmocks.MockFolderService)
		mockSvc.On("ListByUpdatedTimestamp", mock.Anything, int64(1), "main", int64(mirrorInventoryLastTime)).
			Return(rows, nil).Once()
		handler := newTestFolderHandler(mockSvc)

		bucket := mirrorPathBucket("日记")
		c, w := newFolderTestContext("GET", fmt.Sprintf("/api/folders?vault=main&mirror=1&buckets=%d", bucket), "", 1)
		handler.List(c)

		resp := decodeMirrorResponse(t, w.Body.Bytes())
		require.Equal(t, code.Success.Code(), resp.Code)
		require.Len(t, resp.Data.Items, 1)
		assert.Equal(t, "日记", resp.Data.Items[0].Path)
	})

	t.Run("includeDeleted=1 returns tombstone and flag", func(t *testing.T) {
		mockSvc := new(svcmocks.MockFolderService)
		mockSvc.On("ListByUpdatedTimestamp", mock.Anything, int64(1), "main", int64(mirrorInventoryLastTime)).
			Return(rows, nil).Once()
		handler := newTestFolderHandler(mockSvc)

		c, w := newFolderTestContext("GET", "/api/folders?vault=main&mirror=1&includeDeleted=1", "", 1)
		handler.List(c)

		resp := decodeMirrorResponse(t, w.Body.Bytes())
		require.Equal(t, code.Success.Code(), resp.Code)
		assert.True(t, resp.Data.IncludeDeleted)
		require.Len(t, resp.Data.Items, 2)
		assert.True(t, resp.Data.Items[1].Deleted)
		assert.Equal(t, "drev-2", resp.Data.Items[1].Revision)
	})

	t.Run("row missing revision rejects whole manifest", func(t *testing.T) {
		mockSvc := new(svcmocks.MockFolderService)
		mockSvc.On("ListByUpdatedTimestamp", mock.Anything, int64(1), "main", int64(mirrorInventoryLastTime)).
			Return([]*dto.FolderDTO{{Path: "legacy", Revision: ""}}, nil).Once()
		handler := newTestFolderHandler(mockSvc)

		c, w := newFolderTestContext("GET", "/api/folders?vault=main&mirror=1", "", 1)
		handler.List(c)

		assertResponseCode(t, w, code.ErrorFolderListFailed.Code())
	})

	t.Run("invalid includeDeleted rejected before service call", func(t *testing.T) {
		mockSvc := new(svcmocks.MockFolderService)
		handler := newTestFolderHandler(mockSvc)

		c, w := newFolderTestContext("GET", "/api/folders?vault=main&mirror=1&includeDeleted=maybe", "", 1)
		handler.List(c)

		assertResponseCode(t, w, code.ErrorInvalidParams.Code())
		mockSvc.AssertNotCalled(t, "ListByUpdatedTimestamp", mock.Anything, mock.Anything, mock.Anything, mock.Anything)
	})
}
