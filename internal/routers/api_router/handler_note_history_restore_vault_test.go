package api_router

import (
	"testing"

	"github.com/haierkeys/fast-note-sync-service/internal/app"
	svcmocks "github.com/haierkeys/fast-note-sync-service/internal/service/mocks"
	pkgapp "github.com/haierkeys/fast-note-sync-service/pkg/app"
	"github.com/haierkeys/fast-note-sync-service/pkg/code"
	"github.com/stretchr/testify/mock"
)

// 非受限令牌也走服务层校验：服务层因历史/目标笔记与请求库不一致拒绝时，HTTP 返回对应错误码。
func TestNoteHistoryHandler_Restore_ServiceVaultMismatchRejected(t *testing.T) {
	mockSvc := new(svcmocks.MockNoteHistoryService)
	mockSvc.On("RestoreFromHistory", mock.Anything, int64(1), int64(10), "vault-b").
		Return(nil, code.ErrorHistoryNotFound)

	testApp := app.NewTestApp(&app.Services{NoteHistoryService: mockSvc})
	handler := NewNoteHistoryHandler(testApp, pkgapp.NewWebsocketServer(pkgapp.WSConfig{}, testApp))
	c, w := newNoteHistoryTestContext("PUT", "/api/note/history/restore", `{"vault":"vault-b","historyId":10}`, 1)

	handler.Restore(c)

	assertResponseCode(t, w, code.ErrorHistoryNotFound.Code())
	mockSvc.AssertExpectations(t)
}
