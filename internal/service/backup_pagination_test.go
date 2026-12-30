package service

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/haierkeys/fast-note-sync-service/internal/domain"
	domainmocks "github.com/haierkeys/fast-note-sync-service/internal/domain/mocks"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func paginationNotes(from, to int, mtime int64) []*domain.Note {
	notes := make([]*domain.Note, 0, to-from)
	for i := from; i < to; i++ {
		notes = append(notes, &domain.Note{
			ID:      int64(i),
			Path:    fmt.Sprintf("notes/n_%04d", i),
			Content: fmt.Sprintf("body-%d", i),
			Mtime:   mtime,
		})
	}
	return notes
}

func paginationFiles(from, to int, mtime int64) []*domain.File {
	files := make([]*domain.File, 0, to-from)
	for i := from; i < to; i++ {
		files = append(files, &domain.File{
			ID:       int64(i),
			Path:     fmt.Sprintf("assets/f_%04d.bin", i),
			SavePath: fmt.Sprintf("/missing/f_%04d.bin", i),
			Mtime:    mtime,
		})
	}
	return files
}

type collectedResource struct {
	path      string
	isNote    bool
	content   string
	size      int64
	localPath string
	mtime     time.Time
	isDeleted bool
}

// TestBackupService_ForEachResource_FullPaginatesNotesAndFiles verifies that a full
// backup streams notes and attachments page by page (<= backupResourcePageSize per
// batch) using a keyset cursor on the primary key, keeps note-before-attachment
// order and preserves every payload field.
// TestBackupService_ForEachResource_FullPaginatesNotesAndFiles 验证全量备份按主键游标
// 分批遍历笔记与附件（每批 <= backupResourcePageSize），保持先笔记后附件顺序且字段完整。
func TestBackupService_ForEachResource_FullPaginatesNotesAndFiles(t *testing.T) {
	svc := newBackupSvc(new(domainmocks.MockBackupRepository), new(domainmocks.MockVaultRepository), &backupStorageStub{})
	noteRepo := svc.noteRepo.(*domainmocks.MockNoteRepository)
	fileRepo := svc.fileRepo.(*domainmocks.MockFileRepository)

	const uid = int64(7)
	const vaultID = int64(3)
	mtime := time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC)

	type notePage struct {
		beforeID int64
		notes    []*domain.Note
	}
	for _, page := range []notePage{
		{0, paginationNotes(1, 201, mtime.UnixMilli())},
		{200, paginationNotes(201, 401, mtime.UnixMilli())},
		{400, paginationNotes(401, 406, mtime.UnixMilli())},
	} {
		noteRepo.On("ListLiveByIDBefore", mock.Anything, vaultID, uid, page.beforeID, backupResourcePageSize).Return(page.notes, nil).Once()
	}
	type filePage struct {
		beforeID int64
		files    []*domain.File
	}
	for _, page := range []filePage{
		{0, paginationFiles(1, 201, mtime.UnixMilli())},
		{200, paginationFiles(201, 401, mtime.UnixMilli())},
		{400, paginationFiles(401, 403, mtime.UnixMilli())},
	} {
		fileRepo.On("ListLiveByIDBefore", mock.Anything, vaultID, uid, page.beforeID, backupResourcePageSize).Return(page.files, nil).Once()
	}

	var got []collectedResource
	err := svc.forEachResource(context.Background(), uid, &domain.Vault{ID: vaultID}, false, time.Time{}, func(_ *domain.Vault, path string, isNote bool, content []byte, localSize int64, localPath string, mtime time.Time, isDeleted bool) error {
		got = append(got, collectedResource{
			path:      path,
			isNote:    isNote,
			content:   string(content),
			size:      localSize,
			localPath: localPath,
			mtime:     mtime,
			isDeleted: isDeleted,
		})
		return nil
	})
	require.NoError(t, err)
	require.Len(t, got, 405+402)

	for i := 0; i < 405; i++ {
		r := got[i]
		require.True(t, r.isNote, "item %d must be a note", i)
		require.Equal(t, fmt.Sprintf("notes/n_%04d.md", i+1), r.path)
		require.Equal(t, fmt.Sprintf("body-%d", i+1), r.content)
		require.Equal(t, int64(len(r.content)), r.size)
		require.True(t, r.mtime.Equal(mtime))
		require.False(t, r.isDeleted)
	}
	for i := 0; i < 402; i++ {
		r := got[405+i]
		require.False(t, r.isNote, "item %d must be an attachment", 405+i)
		require.Equal(t, fmt.Sprintf("assets/f_%04d.bin", i+1), r.path)
		require.Empty(t, r.content)
		require.Equal(t, fmt.Sprintf("/missing/f_%04d.bin", i+1), r.localPath)
		require.True(t, r.mtime.Equal(mtime))
		require.False(t, r.isDeleted)
	}

	noteRepo.AssertExpectations(t)
	fileRepo.AssertExpectations(t)
}

// TestBackupService_ForEachResource_FullExactPageBoundary verifies that an exact
// page-size result is followed by one empty page (cursor < last id) and stops
// without duplicates.
// TestBackupService_ForEachResource_FullExactPageBoundary 验证结果正好整页时会再取一次
// 空页（游标严格小于上页末 ID）并停止，不产生重复。
func TestBackupService_ForEachResource_FullExactPageBoundary(t *testing.T) {
	svc := newBackupSvc(new(domainmocks.MockBackupRepository), new(domainmocks.MockVaultRepository), &backupStorageStub{})
	noteRepo := svc.noteRepo.(*domainmocks.MockNoteRepository)
	fileRepo := svc.fileRepo.(*domainmocks.MockFileRepository)

	const uid = int64(1)
	const vaultID = int64(2)

	noteRepo.On("ListLiveByIDBefore", mock.Anything, vaultID, uid, int64(0), backupResourcePageSize).
		Return(paginationNotes(1, backupResourcePageSize+1, 1000), nil).Once()
	noteRepo.On("ListLiveByIDBefore", mock.Anything, vaultID, uid, int64(backupResourcePageSize), backupResourcePageSize).
		Return([]*domain.Note{}, nil).Once()
	fileRepo.On("ListLiveByIDBefore", mock.Anything, vaultID, uid, int64(0), backupResourcePageSize).
		Return([]*domain.File{}, nil).Once()

	seen := map[string]int{}
	err := svc.forEachResource(context.Background(), uid, &domain.Vault{ID: vaultID}, false, time.Time{}, func(_ *domain.Vault, path string, _ bool, _ []byte, _ int64, _ string, _ time.Time, _ bool) error {
		seen[path]++
		return nil
	})
	require.NoError(t, err)
	require.Len(t, seen, backupResourcePageSize)
	for path, count := range seen {
		require.Equal(t, 1, count, "duplicate resource %s", path)
	}
	noteRepo.AssertExpectations(t)
	fileRepo.AssertExpectations(t)
}

// TestBackupService_ForEachResource_IncrementalPaginatesByCursor verifies that an
// incremental backup uses the timestamp-filtered keyset cursor calls with beforeID
// stepping to the previous page's last ID and still forwards deleted tombstones.
// TestBackupService_ForEachResource_IncrementalPaginatesByCursor 验证增量备份按时间戳过滤
// 并以主键游标翻页（beforeID 为上页末 ID），并继续转发删除墓碑。
func TestBackupService_ForEachResource_IncrementalPaginatesByCursor(t *testing.T) {
	svc := newBackupSvc(new(domainmocks.MockBackupRepository), new(domainmocks.MockVaultRepository), &backupStorageStub{})
	noteRepo := svc.noteRepo.(*domainmocks.MockNoteRepository)
	fileRepo := svc.fileRepo.(*domainmocks.MockFileRepository)

	const uid = int64(5)
	const vaultID = int64(9)
	lastRun := time.UnixMilli(1_700_000_000_000)
	since := lastRun.UnixMilli()

	notePage1 := paginationNotes(1, 201, 1100)
	notePage2 := []*domain.Note{
		{ID: 201, Path: "notes/deleted.md", Action: domain.NoteActionDelete, Content: "gone", Mtime: 1200},
	}
	noteRepo.On("ListUpdatedByIDBefore", mock.Anything, since, vaultID, uid, int64(0), backupResourcePageSize).Return(notePage1, nil).Once()
	noteRepo.On("ListUpdatedByIDBefore", mock.Anything, since, vaultID, uid, int64(200), backupResourcePageSize).Return(notePage2, nil).Once()

	filePage1 := paginationFiles(1, 201, 1100)
	filePage2 := paginationFiles(201, 401, 1100)
	filePage3 := []*domain.File{
		{ID: 401, Path: "assets/removed.bin", Action: domain.FileActionDelete, Mtime: 1200},
	}
	fileRepo.On("ListUpdatedByIDBefore", mock.Anything, since, vaultID, uid, int64(0), backupResourcePageSize).Return(filePage1, nil).Once()
	fileRepo.On("ListUpdatedByIDBefore", mock.Anything, since, vaultID, uid, int64(200), backupResourcePageSize).Return(filePage2, nil).Once()
	fileRepo.On("ListUpdatedByIDBefore", mock.Anything, since, vaultID, uid, int64(400), backupResourcePageSize).Return(filePage3, nil).Once()

	var got []collectedResource
	err := svc.forEachResource(context.Background(), uid, &domain.Vault{ID: vaultID}, true, lastRun, func(_ *domain.Vault, path string, isNote bool, content []byte, localSize int64, localPath string, mtime time.Time, isDeleted bool) error {
		got = append(got, collectedResource{
			path:      path,
			isNote:    isNote,
			content:   string(content),
			size:      localSize,
			localPath: localPath,
			mtime:     mtime,
			isDeleted: isDeleted,
		})
		return nil
	})
	require.NoError(t, err)
	require.Len(t, got, 201+401)

	lastNote := got[200]
	require.Equal(t, "notes/deleted.md", lastNote.path)
	require.True(t, lastNote.isDeleted)
	require.Equal(t, "gone", lastNote.content)
	require.True(t, lastNote.mtime.Equal(time.UnixMilli(1200)))

	lastFile := got[len(got)-1]
	require.Equal(t, "assets/removed.bin", lastFile.path)
	require.True(t, lastFile.isDeleted)
	require.False(t, lastFile.isNote)
	require.Zero(t, lastFile.size, "deleted attachments must not stat the payload")

	noteRepo.AssertExpectations(t)
	fileRepo.AssertExpectations(t)
}

// TestBackupService_ForEachResource_Errors verifies repository errors are surfaced
// immediately and stop later batches/phases.
// TestBackupService_ForEachResource_Errors 验证仓储错误立即返回并停止后续批次/阶段。
func TestBackupService_ForEachResource_Errors(t *testing.T) {
	const uid = int64(1)
	const vaultID = int64(2)
	boom := errors.New("repo failed")

	t.Run("note full first page", func(t *testing.T) {
		svc := newBackupSvc(new(domainmocks.MockBackupRepository), new(domainmocks.MockVaultRepository), &backupStorageStub{})
		noteRepo := svc.noteRepo.(*domainmocks.MockNoteRepository)
		fileRepo := svc.fileRepo.(*domainmocks.MockFileRepository)
		noteRepo.On("ListLiveByIDBefore", mock.Anything, vaultID, uid, int64(0), backupResourcePageSize).Return(nil, boom).Once()

		called := false
		err := svc.forEachResource(context.Background(), uid, &domain.Vault{ID: vaultID}, false, time.Time{}, func(*domain.Vault, string, bool, []byte, int64, string, time.Time, bool) error {
			called = true
			return nil
		})
		require.ErrorIs(t, err, boom)
		require.False(t, called)
		fileRepo.AssertNotCalled(t, "ListLiveByIDBefore", mock.Anything, vaultID, uid, int64(0), backupResourcePageSize)
	})

	t.Run("note full second page", func(t *testing.T) {
		svc := newBackupSvc(new(domainmocks.MockBackupRepository), new(domainmocks.MockVaultRepository), &backupStorageStub{})
		noteRepo := svc.noteRepo.(*domainmocks.MockNoteRepository)
		fileRepo := svc.fileRepo.(*domainmocks.MockFileRepository)
		noteRepo.On("ListLiveByIDBefore", mock.Anything, vaultID, uid, int64(0), backupResourcePageSize).
			Return(paginationNotes(1, backupResourcePageSize+1, 1000), nil).Once()
		noteRepo.On("ListLiveByIDBefore", mock.Anything, vaultID, uid, int64(backupResourcePageSize), backupResourcePageSize).
			Return(nil, boom).Once()

		count := 0
		err := svc.forEachResource(context.Background(), uid, &domain.Vault{ID: vaultID}, false, time.Time{}, func(*domain.Vault, string, bool, []byte, int64, string, time.Time, bool) error {
			count++
			return nil
		})
		require.ErrorIs(t, err, boom)
		require.Equal(t, backupResourcePageSize, count)
		fileRepo.AssertNotCalled(t, "ListLiveByIDBefore", mock.Anything, vaultID, uid, int64(0), backupResourcePageSize)
	})

	t.Run("note incremental", func(t *testing.T) {
		svc := newBackupSvc(new(domainmocks.MockBackupRepository), new(domainmocks.MockVaultRepository), &backupStorageStub{})
		noteRepo := svc.noteRepo.(*domainmocks.MockNoteRepository)
		lastRun := time.UnixMilli(1700000000000)
		noteRepo.On("ListUpdatedByIDBefore", mock.Anything, lastRun.UnixMilli(), vaultID, uid, int64(0), backupResourcePageSize).
			Return(nil, boom).Once()

		err := svc.forEachResource(context.Background(), uid, &domain.Vault{ID: vaultID}, true, lastRun, func(*domain.Vault, string, bool, []byte, int64, string, time.Time, bool) error {
			t.Fatal("action must not run on error")
			return nil
		})
		require.ErrorIs(t, err, boom)
	})

	t.Run("file full first page", func(t *testing.T) {
		svc := newBackupSvc(new(domainmocks.MockBackupRepository), new(domainmocks.MockVaultRepository), &backupStorageStub{})
		noteRepo := svc.noteRepo.(*domainmocks.MockNoteRepository)
		fileRepo := svc.fileRepo.(*domainmocks.MockFileRepository)
		noteRepo.On("ListLiveByIDBefore", mock.Anything, vaultID, uid, int64(0), backupResourcePageSize).
			Return([]*domain.Note{}, nil).Once()
		fileRepo.On("ListLiveByIDBefore", mock.Anything, vaultID, uid, int64(0), backupResourcePageSize).
			Return(nil, boom).Once()

		err := svc.forEachResource(context.Background(), uid, &domain.Vault{ID: vaultID}, false, time.Time{}, func(*domain.Vault, string, bool, []byte, int64, string, time.Time, bool) error {
			t.Fatal("action must not run on error")
			return nil
		})
		require.ErrorIs(t, err, boom)
	})

	t.Run("file incremental", func(t *testing.T) {
		svc := newBackupSvc(new(domainmocks.MockBackupRepository), new(domainmocks.MockVaultRepository), &backupStorageStub{})
		noteRepo := svc.noteRepo.(*domainmocks.MockNoteRepository)
		fileRepo := svc.fileRepo.(*domainmocks.MockFileRepository)
		lastRun := time.UnixMilli(1700000000000)
		noteRepo.On("ListUpdatedByIDBefore", mock.Anything, lastRun.UnixMilli(), vaultID, uid, int64(0), backupResourcePageSize).
			Return([]*domain.Note{}, nil).Once()
		fileRepo.On("ListUpdatedByIDBefore", mock.Anything, lastRun.UnixMilli(), vaultID, uid, int64(0), backupResourcePageSize).
			Return(nil, boom).Once()

		err := svc.forEachResource(context.Background(), uid, &domain.Vault{ID: vaultID}, true, lastRun, func(*domain.Vault, string, bool, []byte, int64, string, time.Time, bool) error {
			t.Fatal("action must not run on error")
			return nil
		})
		require.ErrorIs(t, err, boom)
	})
}

// TestBackupService_ForEachResource_Cancellation verifies cancellation before the
// walk, mid-batch and at a page boundary stops work and returns context.Canceled.
// TestBackupService_ForEachResource_Cancellation 验证遍历前、批内、页边界取消都会停止并
// 返回 context.Canceled。
func TestBackupService_ForEachResource_Cancellation(t *testing.T) {
	const uid = int64(1)
	const vaultID = int64(2)

	t.Run("pre-canceled context", func(t *testing.T) {
		svc := newBackupSvc(new(domainmocks.MockBackupRepository), new(domainmocks.MockVaultRepository), &backupStorageStub{})
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		err := svc.forEachResource(ctx, uid, &domain.Vault{ID: vaultID}, false, time.Time{}, func(*domain.Vault, string, bool, []byte, int64, string, time.Time, bool) error {
			t.Fatal("action must not run")
			return nil
		})
		require.ErrorIs(t, err, context.Canceled)
	})

	t.Run("canceled mid batch", func(t *testing.T) {
		svc := newBackupSvc(new(domainmocks.MockBackupRepository), new(domainmocks.MockVaultRepository), &backupStorageStub{})
		noteRepo := svc.noteRepo.(*domainmocks.MockNoteRepository)
		fileRepo := svc.fileRepo.(*domainmocks.MockFileRepository)
		noteRepo.On("ListLiveByIDBefore", mock.Anything, vaultID, uid, int64(0), backupResourcePageSize).
			Return(paginationNotes(1, 11, 1000), nil).Once()
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		calls := 0
		err := svc.forEachResource(ctx, uid, &domain.Vault{ID: vaultID}, false, time.Time{}, func(*domain.Vault, string, bool, []byte, int64, string, time.Time, bool) error {
			calls++
			cancel()
			return nil
		})
		require.ErrorIs(t, err, context.Canceled)
		require.Equal(t, 1, calls)
		fileRepo.AssertNotCalled(t, "ListLiveByIDBefore", mock.Anything, vaultID, uid, int64(0), backupResourcePageSize)
	})

	t.Run("canceled at page boundary", func(t *testing.T) {
		svc := newBackupSvc(new(domainmocks.MockBackupRepository), new(domainmocks.MockVaultRepository), &backupStorageStub{})
		noteRepo := svc.noteRepo.(*domainmocks.MockNoteRepository)
		fileRepo := svc.fileRepo.(*domainmocks.MockFileRepository)
		noteRepo.On("ListLiveByIDBefore", mock.Anything, vaultID, uid, int64(0), backupResourcePageSize).
			Return(paginationNotes(1, backupResourcePageSize+1, 1000), nil).Once()
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		calls := 0
		err := svc.forEachResource(ctx, uid, &domain.Vault{ID: vaultID}, false, time.Time{}, func(*domain.Vault, string, bool, []byte, int64, string, time.Time, bool) error {
			calls++
			if calls == backupResourcePageSize {
				cancel()
			}
			return nil
		})
		require.ErrorIs(t, err, context.Canceled)
		require.Equal(t, backupResourcePageSize, calls)
		noteRepo.AssertNotCalled(t, "ListLiveByIDBefore", mock.Anything, vaultID, uid, int64(backupResourcePageSize), backupResourcePageSize)
		fileRepo.AssertNotCalled(t, "ListLiveByIDBefore", mock.Anything, vaultID, uid, int64(0), backupResourcePageSize)
	})
}

// TestBackupService_ExportArchiveFiles_PaginatesAndPreservesOutput verifies the
// archive export keeps its existing output semantics across pages: extensionless
// notes gain .md, non-.md extensions are still suffixed with .md (current repo
// behavior), contents and mtimes are preserved, and attachments are copied.
// TestBackupService_ExportArchiveFiles_PaginatesAndPreservesOutput 验证跨页导出保持既有
// 产物语义：无扩展名笔记补 .md、非 .md 扩展名仍补 .md（本仓既有行为），正文与修改
// 时间保留，附件正常复制。
func TestBackupService_ExportArchiveFiles_PaginatesAndPreservesOutput(t *testing.T) {
	vaultRepo := new(domainmocks.MockVaultRepository)
	svc := newBackupSvc(new(domainmocks.MockBackupRepository), vaultRepo, &backupStorageStub{})
	noteRepo := svc.noteRepo.(*domainmocks.MockNoteRepository)
	fileRepo := svc.fileRepo.(*domainmocks.MockFileRepository)

	const uid = int64(7)
	const vaultID = int64(2)
	vaultRepo.On("GetByID", mock.Anything, vaultID, uid).Return(&domain.Vault{ID: vaultID, Name: "main"}, nil)

	noteMtime := time.Date(2025, 3, 15, 8, 30, 0, 0, time.UTC)
	attMtime := time.Date(2024, 11, 20, 14, 0, 0, 0, time.UTC)

	page1 := paginationNotes(1, 201, noteMtime.UnixMilli())
	page2 := []*domain.Note{
		{ID: 201, Path: "boards/diagram.canvas", Content: `{"nodes":[]}`, Mtime: noteMtime.UnixMilli()},
		{ID: 202, Path: "readme.txt", Content: "plain text", Mtime: noteMtime.UnixMilli()},
		{ID: 203, Path: "doc.md", Content: "# md", Mtime: noteMtime.UnixMilli()},
	}
	noteRepo.On("ListLiveByIDBefore", mock.Anything, vaultID, uid, int64(0), backupResourcePageSize).Return(page1, nil).Once()
	noteRepo.On("ListLiveByIDBefore", mock.Anything, vaultID, uid, int64(200), backupResourcePageSize).Return(page2, nil).Once()

	srcDir := t.TempDir()
	attSrc := filepath.Join(srcDir, "pic.png")
	require.NoError(t, os.WriteFile(attSrc, []byte("PNGDATA"), 0o644))
	fileRepo.On("ListLiveByIDBefore", mock.Anything, vaultID, uid, int64(0), backupResourcePageSize).
		Return([]*domain.File{{ID: 1, Path: "assets/pic.png", SavePath: attSrc, Mtime: attMtime.UnixMilli()}}, nil).Once()

	targetDir := t.TempDir()
	count, _, err := svc.exportArchiveFiles(context.Background(), uid, vaultID, targetDir, false, time.Time{})
	require.NoError(t, err)
	require.Equal(t, int64(203+1), count)

	require.FileExists(t, filepath.Join(targetDir, "notes/n_0001.md"))
	require.FileExists(t, filepath.Join(targetDir, "boards/diagram.canvas.md"))
	require.NoFileExists(t, filepath.Join(targetDir, "boards/diagram.canvas"))
	require.FileExists(t, filepath.Join(targetDir, "readme.txt.md"))
	require.NoFileExists(t, filepath.Join(targetDir, "readme.txt"))
	require.FileExists(t, filepath.Join(targetDir, "doc.md"))
	require.NoFileExists(t, filepath.Join(targetDir, "doc.md.md"))
	require.FileExists(t, filepath.Join(targetDir, "assets/pic.png"))

	body, err := os.ReadFile(filepath.Join(targetDir, "boards/diagram.canvas.md"))
	require.NoError(t, err)
	require.Equal(t, `{"nodes":[]}`, string(body))

	for _, name := range []string{"notes/n_0001.md", "boards/diagram.canvas.md", "readme.txt.md", "doc.md"} {
		info, statErr := os.Stat(filepath.Join(targetDir, name))
		require.NoError(t, statErr)
		require.True(t, info.ModTime().Equal(noteMtime), "%s mtime: %v", name, info.ModTime())
	}
	attInfo, err := os.Stat(filepath.Join(targetDir, "assets/pic.png"))
	require.NoError(t, err)
	require.True(t, attInfo.ModTime().Equal(attMtime), "attachment mtime: %v", attInfo.ModTime())

	noteRepo.AssertExpectations(t)
	fileRepo.AssertExpectations(t)
}
