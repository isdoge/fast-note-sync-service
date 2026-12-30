package mcp_router

import (
	"testing"

	"github.com/haierkeys/fast-note-sync-service/internal/dto"
	svcmocks "github.com/haierkeys/fast-note-sync-service/internal/service/mocks"
	"github.com/haierkeys/fast-note-sync-service/pkg/code"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

// 未受库白名单限制的令牌恢复时，MCP 也必须把历史所属库名传给服务层，由服务层校验目标笔记同库。
func TestMCPNoteHistoryRestore_PassesResolvedVault(t *testing.T) {
	noteSvc := new(svcmocks.MockNoteService)
	fileSvc := new(svcmocks.MockFileService)
	folderSvc := new(svcmocks.MockFolderService)
	vaultSvc := new(svcmocks.MockVaultService)
	historySvc := new(svcmocks.MockNoteHistoryService)
	srv := newBaselineMCPTestServer(t, noteSvc, fileSvc, folderSvc, vaultSvc, historySvc)

	historySvc.On("Get", mock.Anything, int64(1), int64(7)).
		Return(&dto.NoteHistoryDTO{ID: 7, VaultID: 2, Path: "a.md"}, nil).Once()
	vaultSvc.On("Get", mock.Anything, int64(1), int64(2)).
		Return(&dto.VaultDTO{ID: 2, Name: "vault-b"}, nil).Once()
	historySvc.On("RestoreFromHistory", mock.Anything, int64(1), int64(7), "vault-b").
		Return(&dto.NoteDTO{Path: "a.md", Revision: "rev-b"}, nil).Once()

	result, err := callMCPTool(mcpToolCtx("p:mcp c:t f:note_w"), srv, "note_history_restore", map[string]any{"id": float64(7)})
	require.NoError(t, err)
	require.False(t, result.IsError)
	out := structuredAs[mcpNoteMutationOutput](t, result)
	require.Equal(t, "history_restore", out.Operation)
	require.Equal(t, "vault-b", out.Vault)
	require.Equal(t, "rev-b", out.Note.Revision)
	historySvc.AssertExpectations(t)
}

// 历史所属库无法解析时必须拒绝，不能以空库名调用恢复。
func TestMCPNoteHistoryRestore_UnresolvedVaultRejected(t *testing.T) {
	noteSvc := new(svcmocks.MockNoteService)
	fileSvc := new(svcmocks.MockFileService)
	folderSvc := new(svcmocks.MockFolderService)
	vaultSvc := new(svcmocks.MockVaultService)
	historySvc := new(svcmocks.MockNoteHistoryService)
	srv := newBaselineMCPTestServer(t, noteSvc, fileSvc, folderSvc, vaultSvc, historySvc)

	historySvc.On("Get", mock.Anything, int64(1), int64(7)).
		Return(&dto.NoteHistoryDTO{ID: 7, VaultID: 2, Path: "a.md"}, nil).Once()
	vaultSvc.On("Get", mock.Anything, int64(1), int64(2)).
		Return(nil, code.ErrorVaultNotFound).Once()

	result, err := callMCPTool(mcpToolCtx("p:mcp c:t f:note_w"), srv, "note_history_restore", map[string]any{"id": float64(7)})
	require.NoError(t, err)
	require.True(t, result.IsError)
	require.Contains(t, result.Content[0].(mcp.TextContent).Text, "vault not found for history 7")
	historySvc.AssertNotCalled(t, "RestoreFromHistory", mock.Anything, mock.Anything, mock.Anything, mock.Anything)
}

// 服务层因目标笔记跨库拒绝时，MCP 把错误返回给调用方且不输出恢复结果。
func TestMCPNoteHistoryRestore_TargetNoteCrossVaultRejected(t *testing.T) {
	noteSvc := new(svcmocks.MockNoteService)
	fileSvc := new(svcmocks.MockFileService)
	folderSvc := new(svcmocks.MockFolderService)
	vaultSvc := new(svcmocks.MockVaultService)
	historySvc := new(svcmocks.MockNoteHistoryService)
	srv := newBaselineMCPTestServer(t, noteSvc, fileSvc, folderSvc, vaultSvc, historySvc)

	historySvc.On("Get", mock.Anything, int64(1), int64(7)).
		Return(&dto.NoteHistoryDTO{ID: 7, VaultID: 1, Path: "a.md"}, nil).Once()
	vaultSvc.On("Get", mock.Anything, int64(1), int64(1)).
		Return(&dto.VaultDTO{ID: 1, Name: "vault-a"}, nil).Once()
	historySvc.On("RestoreFromHistory", mock.Anything, int64(1), int64(7), "vault-a").
		Return(nil, code.ErrorNoteNotFound).Once()

	result, err := callMCPTool(mcpToolCtx("p:mcp c:t f:note_w"), srv, "note_history_restore", map[string]any{"id": float64(7)})
	require.NoError(t, err)
	require.True(t, result.IsError)
	require.NotEmpty(t, result.Content)
	historySvc.AssertExpectations(t)
}
