package service_test

import (
	"context"
	"testing"

	"github.com/haierkeys/fast-note-sync-service/internal/domain"
	domainmocks "github.com/haierkeys/fast-note-sync-service/internal/domain/mocks"
	"github.com/haierkeys/fast-note-sync-service/internal/service"
	servicemocks "github.com/haierkeys/fast-note-sync-service/internal/service/mocks"
	"github.com/haierkeys/fast-note-sync-service/pkg/code"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
)

func newRestoreVaultTestService(
	vaultSvc service.VaultService,
	historyRepo *domainmocks.MockNoteHistoryRepository,
	noteRepo *domainmocks.MockNoteRepository,
) service.NoteHistoryService {
	keepUnlimited := 0
	return service.NewNoteHistoryService(
		historyRepo, noteRepo, nil, vaultSvc, nil, nil, nil, nil,
		zap.NewNop(), &service.AppServiceConfig{HistoryKeepVersions: &keepUnlimited},
	)
}

// 空库名必须在任何读写之前被拒绝，避免调用方省略库名绕过隔离。
func TestNoteHistoryService_RestoreFromHistory_EmptyVaultRejected(t *testing.T) {
	historyRepo := new(domainmocks.MockNoteHistoryRepository)
	noteRepo := new(domainmocks.MockNoteRepository)
	svc := newRestoreVaultTestService(nil, historyRepo, noteRepo)

	_, err := svc.RestoreFromHistory(context.Background(), 9, 55, "")
	require.ErrorIs(t, err, code.ErrorInvalidParams)

	historyRepo.AssertNotCalled(t, "GetByID", mock.Anything, mock.Anything, mock.Anything)
	noteRepo.AssertNotCalled(t, "GetByID", mock.Anything, mock.Anything, mock.Anything)
	noteRepo.AssertNotCalled(t, "Update", mock.Anything, mock.Anything, mock.Anything)
}

// 请求库不存在时返回 ErrorVaultNotFound（MustGetID 只查询不创建），且不读取历史或写笔记。
func TestNoteHistoryService_RestoreFromHistory_UnknownVaultRejected(t *testing.T) {
	historyRepo := new(domainmocks.MockNoteHistoryRepository)
	noteRepo := new(domainmocks.MockNoteRepository)
	vaultSvc := new(servicemocks.MockVaultService)
	vaultSvc.On("MustGetID", mock.Anything, int64(9), "missing").Return(int64(0), code.ErrorVaultNotFound)
	svc := newRestoreVaultTestService(vaultSvc, historyRepo, noteRepo)

	_, err := svc.RestoreFromHistory(context.Background(), 9, 55, "missing")
	require.ErrorIs(t, err, code.ErrorVaultNotFound)

	vaultSvc.AssertExpectations(t)
	historyRepo.AssertNotCalled(t, "GetByID", mock.Anything, mock.Anything, mock.Anything)
	noteRepo.AssertNotCalled(t, "GetByID", mock.Anything, mock.Anything, mock.Anything)
	noteRepo.AssertNotCalled(t, "Update", mock.Anything, mock.Anything, mock.Anything)
}

// 历史属于 vault-a，请求却指明 vault-b：必须按历史不存在拒绝，不读取目标笔记、不写库、不生成新历史。
func TestNoteHistoryService_RestoreFromHistory_HistoryVaultMismatchRejected(t *testing.T) {
	historyRepo := new(domainmocks.MockNoteHistoryRepository)
	noteRepo := new(domainmocks.MockNoteRepository)
	vaultSvc := new(servicemocks.MockVaultService)
	vaultSvc.On("MustGetID", mock.Anything, int64(9), "vault-b").Return(int64(2), nil)
	historyRepo.On("GetByID", mock.Anything, int64(55), int64(9)).
		Return(&domain.NoteHistory{ID: 55, NoteID: 7, VaultID: 1, Content: "secret", Version: 1}, nil)
	svc := newRestoreVaultTestService(vaultSvc, historyRepo, noteRepo)

	_, err := svc.RestoreFromHistory(context.Background(), 9, 55, "vault-b")
	require.ErrorIs(t, err, code.ErrorHistoryNotFound)

	noteRepo.AssertNotCalled(t, "GetByID", mock.Anything, mock.Anything, mock.Anything)
	noteRepo.AssertNotCalled(t, "Update", mock.Anything, mock.Anything, mock.Anything)
	historyRepo.AssertNotCalled(t, "GetLatestVersion", mock.Anything, mock.Anything, mock.Anything)
	historyRepo.AssertNotCalled(t, "Create", mock.Anything, mock.Anything, mock.Anything)
	noteRepo.AssertNotCalled(t, "UpdateSnapshot", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything)
}

// 历史属于 vault-a 但目标笔记落在 vault-b：必须在 Update/ProcessDelay 之前拒绝，避免跨库改写。
func TestNoteHistoryService_RestoreFromHistory_TargetNoteVaultMismatchRejected(t *testing.T) {
	historyRepo := new(domainmocks.MockNoteHistoryRepository)
	noteRepo := new(domainmocks.MockNoteRepository)
	vaultSvc := new(servicemocks.MockVaultService)
	vaultSvc.On("MustGetID", mock.Anything, int64(9), "vault-a").Return(int64(1), nil)
	historyRepo.On("GetByID", mock.Anything, int64(55), int64(9)).
		Return(&domain.NoteHistory{ID: 55, NoteID: 7, VaultID: 1, Content: "secret", Version: 1}, nil)
	noteRepo.On("GetByID", mock.Anything, int64(7), int64(9)).
		Return(&domain.Note{ID: 7, VaultID: 2, Path: "a.md", Content: "current", Version: 2}, nil)
	svc := newRestoreVaultTestService(vaultSvc, historyRepo, noteRepo)

	_, err := svc.RestoreFromHistory(context.Background(), 9, 55, "vault-a")
	require.ErrorIs(t, err, code.ErrorNoteNotFound)

	noteRepo.AssertNotCalled(t, "Update", mock.Anything, mock.Anything, mock.Anything)
	noteRepo.AssertNotCalled(t, "UpdateSnapshot", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything)
	historyRepo.AssertNotCalled(t, "GetLatestVersion", mock.Anything, mock.Anything, mock.Anything)
	historyRepo.AssertNotCalled(t, "Create", mock.Anything, mock.Anything, mock.Anything)
}
