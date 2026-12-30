package service_test

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/haierkeys/fast-note-sync-service/internal/domain"
	domainmocks "github.com/haierkeys/fast-note-sync-service/internal/domain/mocks"
	"github.com/haierkeys/fast-note-sync-service/internal/service"
	servicemocks "github.com/haierkeys/fast-note-sync-service/internal/service/mocks"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
)

// serialProbeNoteRepo 记录 GetByID 的最大并发数，并在返回前制造重叠窗口。
type serialProbeNoteRepo struct {
	*domainmocks.MockNoteRepository
	note      *domain.Note
	delay     time.Duration
	active    int32
	maxActive int32
}

func (r *serialProbeNoteRepo) GetByID(_ context.Context, _ int64, _ int64) (*domain.Note, error) {
	cur := atomic.AddInt32(&r.active, 1)
	for {
		max := atomic.LoadInt32(&r.maxActive)
		if cur <= max || atomic.CompareAndSwapInt32(&r.maxActive, max, cur) {
			break
		}
	}
	if r.delay > 0 {
		time.Sleep(r.delay)
	}
	atomic.AddInt32(&r.active, -1)
	copyNote := *r.note
	return &copyNote, nil
}

func (r *serialProbeNoteRepo) UpdateSnapshot(_ context.Context, _ string, _ string, _ int64, _ int64, _ int64) error {
	return nil
}

// blockingNoteRepo 在指定 uid 的 GetByID 上阻塞，用于验证不同 uid 之间不会互相阻塞。
type blockingNoteRepo struct {
	*domainmocks.MockNoteRepository
	note       *domain.Note
	blockedUID int64
	entered    chan struct{}
	release    chan struct{}
	enteredOne sync.Once
}

func (r *blockingNoteRepo) GetByID(_ context.Context, _ int64, uid int64) (*domain.Note, error) {
	if uid == r.blockedUID {
		r.enteredOne.Do(func() { close(r.entered) })
		<-r.release
	}
	copyNote := *r.note
	return &copyNote, nil
}

func (r *blockingNoteRepo) UpdateSnapshot(_ context.Context, _ string, _ string, _ int64, _ int64, _ int64) error {
	return nil
}

// serialProbeHistoryRepo 维护最新版本号并记录每次 Create 的版本号。
type serialProbeHistoryRepo struct {
	*domainmocks.MockNoteHistoryRepository
	mu       sync.Mutex
	latest   int64
	versions []int64
}

func (r *serialProbeHistoryRepo) GetLatestVersion(_ context.Context, _ int64, _ int64) (int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.latest, nil
}

func (r *serialProbeHistoryRepo) Create(_ context.Context, history *domain.NoteHistory, _ int64) (*domain.NoteHistory, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.versions = append(r.versions, history.Version)
	if history.Version > r.latest {
		r.latest = history.Version
	}
	return &domain.NoteHistory{ID: history.Version}, nil
}

func newProbeHistorySvc(noteRepo domain.NoteRepository, historyRepo domain.NoteHistoryRepository) service.NoteHistoryService {
	keepUnlimited := 0
	return service.NewNoteHistoryService(historyRepo, noteRepo, nil, nil, nil, nil, nil, nil, zap.NewNop(), &service.AppServiceConfig{HistoryKeepVersions: &keepUnlimited})
}

// TestNoteHistoryService_ProcessDelay_SerializesSameNote 验证同一 uid+noteID 的并发
// ProcessDelay 必须串行执行，不会同时读到同一快照而生成重复版本号。
func TestNoteHistoryService_ProcessDelay_SerializesSameNote(t *testing.T) {
	noteRepo := &serialProbeNoteRepo{
		MockNoteRepository: new(domainmocks.MockNoteRepository),
		note: &domain.Note{
			ID: 5, VaultID: 1, Path: "a.md",
			Content: "after", ContentHash: "h2",
			ContentLastSnapshot: "before", ContentLastSnapshotHash: "h1",
			Version: 3,
		},
		delay: 25 * time.Millisecond,
	}
	historyRepo := &serialProbeHistoryRepo{
		MockNoteHistoryRepository: new(domainmocks.MockNoteHistoryRepository),
		latest:                    3,
	}
	svc := newProbeHistorySvc(noteRepo, historyRepo)

	const callers = 4
	start := make(chan struct{})
	errs := make(chan error, callers)
	var wg sync.WaitGroup
	for i := 0; i < callers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			errs <- svc.ProcessDelay(context.Background(), 5, 9)
		}()
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}

	require.EqualValues(t, 1, atomic.LoadInt32(&noteRepo.maxActive), "同一笔记的 ProcessDelay 必须串行执行")
	historyRepo.mu.Lock()
	defer historyRepo.mu.Unlock()
	require.Len(t, historyRepo.versions, callers)
	for i, v := range historyRepo.versions {
		require.EqualValues(t, int64(4+i), v, "第 %d 次保存的版本号应连续递增且不重复", i)
	}
}

// TestNoteHistoryService_ProcessDelay_DoesNotBlockDifferentUID 验证锁粒度包含 uid：
// 同一 noteID 在不同 uid 下互不阻塞。
func TestNoteHistoryService_ProcessDelay_DoesNotBlockDifferentUID(t *testing.T) {
	noteRepo := &blockingNoteRepo{
		MockNoteRepository: new(domainmocks.MockNoteRepository),
		note: &domain.Note{
			ID: 5, VaultID: 1, Path: "a.md",
			Content: "after", ContentHash: "h2",
			ContentLastSnapshot: "before", ContentLastSnapshotHash: "h1",
			Version: 3,
		},
		blockedUID: 9,
		entered:    make(chan struct{}),
		release:    make(chan struct{}),
	}
	historyRepo := &serialProbeHistoryRepo{
		MockNoteHistoryRepository: new(domainmocks.MockNoteHistoryRepository),
		latest:                    3,
	}
	svc := newProbeHistorySvc(noteRepo, historyRepo)

	doneBlocked := make(chan error, 1)
	go func() { doneBlocked <- svc.ProcessDelay(context.Background(), 5, 9) }()
	select {
	case <-noteRepo.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("uid=9 未进入 ProcessDelay")
	}

	doneOther := make(chan error, 1)
	go func() { doneOther <- svc.ProcessDelay(context.Background(), 5, 8) }()
	select {
	case err := <-doneOther:
		require.NoError(t, err)
	case <-time.After(2 * time.Second):
		t.Fatal("不同 uid 的同一 noteID 不应被串行锁阻塞")
	}

	close(noteRepo.release)
	require.NoError(t, <-doneBlocked)
}

// TestNoteHistoryService_RestoreFromHistory_DoesNotDeadlockOnProcessDelayLock 验证
// RestoreFromHistory 外层没有持 ProcessDelay 的同一把锁，内部调用 ProcessDelay 不会自锁。
func TestNoteHistoryService_RestoreFromHistory_DoesNotDeadlockOnProcessDelayLock(t *testing.T) {
	noteRepo := new(domainmocks.MockNoteRepository)
	historyRepo := new(domainmocks.MockNoteHistoryRepository)
	folderSvc := new(servicemocks.MockFolderService)
	noteSvc := new(servicemocks.MockNoteService)

	note := &domain.Note{
		ID: 7, VaultID: 3, Path: "a.md", PathHash: "ha",
		Content: "current", ContentHash: "hcur",
		ContentLastSnapshot: "snap", ContentLastSnapshotHash: "hsnap",
		Version: 2,
	}
	history := &domain.NoteHistory{ID: 55, NoteID: 7, VaultID: 3, Content: "restored", DiffPatch: "", Version: 1}

	historyRepo.On("GetByID", mock.Anything, int64(55), int64(9)).Return(history, nil)
	noteRepo.On("GetByID", mock.Anything, int64(7), int64(9)).Return(note, nil)
	noteRepo.On("Update", mock.Anything, mock.AnythingOfType("*domain.Note"), int64(9)).Return(note, nil)
	historyRepo.On("GetLatestVersion", mock.Anything, int64(7), int64(9)).Return(int64(2), nil).Maybe()
	historyRepo.On("Create", mock.Anything, mock.AnythingOfType("*domain.NoteHistory"), int64(9)).Return(&domain.NoteHistory{ID: 1}, nil).Maybe()
	noteRepo.On("UpdateSnapshot", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(nil).Maybe()
	folderSvc.On("SyncResourceFID", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(nil).Maybe()
	noteSvc.On("CountSizeSum", mock.Anything, mock.Anything, mock.Anything).Return(nil).Maybe()
	noteSvc.On("UpdateNoteLinks", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).Maybe()
	noteSvc.On("UpdateNoteTags", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).Maybe()

	keepUnlimited := 0
	vaultSvc := new(servicemocks.MockVaultService)
	vaultSvc.On("MustGetID", mock.Anything, int64(9), "v").Return(int64(3), nil)
	svc := service.NewNoteHistoryService(historyRepo, noteRepo, nil, vaultSvc, folderSvc, noteSvc, nil, nil, zap.NewNop(), &service.AppServiceConfig{HistoryKeepVersions: &keepUnlimited})

	done := make(chan error, 1)
	go func() {
		_, err := svc.RestoreFromHistory(context.Background(), 9, 55, "v")
		done <- err
	}()
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(2 * time.Second):
		t.Fatal("RestoreFromHistory 不应因外层持同锁与内部 ProcessDelay 自锁死锁")
	}
}
