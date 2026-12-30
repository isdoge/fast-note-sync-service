package service_test

import (
	"context"
	"errors"
	"testing"

	"github.com/haierkeys/fast-note-sync-service/internal/domain"
	domainmocks "github.com/haierkeys/fast-note-sync-service/internal/domain/mocks"
	"github.com/haierkeys/fast-note-sync-service/internal/service"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
)

func newHistorySvcWithKeep(noteRepo *domainmocks.MockNoteRepository, historyRepo *domainmocks.MockNoteHistoryRepository, keep *int) service.NoteHistoryService {
	return service.NewNoteHistoryService(historyRepo, noteRepo, nil, nil, nil, nil, nil, nil, zap.NewNop(), &service.AppServiceConfig{HistoryKeepVersions: keep})
}

func setupProcessDelayMocks(t *testing.T, noteRepo *domainmocks.MockNoteRepository, historyRepo *domainmocks.MockNoteHistoryRepository) {
	t.Helper()
	note := &domain.Note{
		ID: 42, VaultID: 10, Path: "a.md",
		Content: "after", ContentHash: "h2",
		ContentLastSnapshot: "before", ContentLastSnapshotHash: "h1",
		Version: 4,
	}
	noteRepo.On("GetByID", mock.Anything, int64(42), int64(1)).Return(note, nil)
	historyRepo.On("GetLatestVersion", mock.Anything, int64(42), int64(1)).Return(int64(4), nil)
	historyRepo.On("Create", mock.Anything, mock.AnythingOfType("*domain.NoteHistory"), int64(1)).
		Return(&domain.NoteHistory{ID: 100, NoteID: 42, Version: 5}, nil)
	noteRepo.On("UpdateSnapshot", mock.Anything, "after", "h2", int64(5), int64(42), int64(1)).Return(nil)
}

// TestNoteHistoryService_ProcessDelay_CleanupUsesDeleteExcessByNoteID 验证保存历史后
// 通过 DeleteExcessByNoteID 直接清理超量版本，不再先 ListByNoteID 读正文再逐条 Delete。
func TestNoteHistoryService_ProcessDelay_CleanupUsesDeleteExcessByNoteID(t *testing.T) {
	noteRepo := new(domainmocks.MockNoteRepository)
	historyRepo := new(domainmocks.MockNoteHistoryRepository)
	setupProcessDelayMocks(t, noteRepo, historyRepo)

	keep := 3
	historyRepo.On("DeleteExcessByNoteID", mock.Anything, int64(42), 3, int64(1)).Return(nil)

	require.NoError(t, newHistorySvcWithKeep(noteRepo, historyRepo, &keep).ProcessDelay(context.Background(), 42, 1))

	historyRepo.AssertNotCalled(t, "ListByNoteID", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything)
	historyRepo.AssertNotCalled(t, "Delete", mock.Anything, mock.Anything, mock.Anything)
	historyRepo.AssertExpectations(t)
	noteRepo.AssertExpectations(t)
}

// TestNoteHistoryService_ProcessDelay_KeepZeroSkipsCleanup 验证 keepVersions=0 表示无限保留，
// 不触发任何清理调用。
func TestNoteHistoryService_ProcessDelay_KeepZeroSkipsCleanup(t *testing.T) {
	noteRepo := new(domainmocks.MockNoteRepository)
	historyRepo := new(domainmocks.MockNoteHistoryRepository)
	setupProcessDelayMocks(t, noteRepo, historyRepo)

	keep := 0
	require.NoError(t, newHistorySvcWithKeep(noteRepo, historyRepo, &keep).ProcessDelay(context.Background(), 42, 1))

	historyRepo.AssertNotCalled(t, "DeleteExcessByNoteID", mock.Anything, mock.Anything, mock.Anything, mock.Anything)
	historyRepo.AssertNotCalled(t, "ListByNoteID", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything)
	historyRepo.AssertExpectations(t)
}

// TestNoteHistoryService_ProcessDelay_NilKeepDefaultsTo100 验证未配置保留数时默认保留 100 版。
func TestNoteHistoryService_ProcessDelay_NilKeepDefaultsTo100(t *testing.T) {
	noteRepo := new(domainmocks.MockNoteRepository)
	historyRepo := new(domainmocks.MockNoteHistoryRepository)
	setupProcessDelayMocks(t, noteRepo, historyRepo)

	historyRepo.On("DeleteExcessByNoteID", mock.Anything, int64(42), 100, int64(1)).Return(nil)

	svc := service.NewNoteHistoryService(historyRepo, noteRepo, nil, nil, nil, nil, nil, nil, zap.NewNop(), &service.AppServiceConfig{})
	require.NoError(t, svc.ProcessDelay(context.Background(), 42, 1))

	historyRepo.AssertExpectations(t)
	noteRepo.AssertExpectations(t)
}

// TestNoteHistoryService_ProcessDelay_CleanupErrorDoesNotFailMainFlow 验证清理失败只记录告警，
// 不影响保存历史与更新快照的主流程。
func TestNoteHistoryService_ProcessDelay_CleanupErrorDoesNotFailMainFlow(t *testing.T) {
	noteRepo := new(domainmocks.MockNoteRepository)
	historyRepo := new(domainmocks.MockNoteHistoryRepository)
	setupProcessDelayMocks(t, noteRepo, historyRepo)

	keep := 2
	historyRepo.On("DeleteExcessByNoteID", mock.Anything, int64(42), 2, int64(1)).Return(errors.New("boom"))

	require.NoError(t, newHistorySvcWithKeep(noteRepo, historyRepo, &keep).ProcessDelay(context.Background(), 42, 1))

	historyRepo.AssertExpectations(t)
	noteRepo.AssertExpectations(t)
}
