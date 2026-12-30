package websocket_router

import (
	"testing"
	"time"
)

func TestSyncDownloadExpiredKeepsLiveConnection(t *testing.T) {
	now := time.Now()
	open := make(chan struct{})
	e := &syncDownloadEntry{UpdatedAt: now.Add(-30 * time.Minute), ConnDone: open}
	if syncDownloadExpired(e, now) {
		t.Fatal("entry of a live connection must survive past the idle TTL while the client processes a page")
	}
	close(open)
	if !syncDownloadExpired(e, now) {
		t.Fatal("entry must be evicted once its connection is closed")
	}
}

func TestSyncDownloadExpiredFallbacks(t *testing.T) {
	now := time.Now()
	if syncDownloadExpired(&syncDownloadEntry{UpdatedAt: now.Add(-5 * time.Minute)}, now) {
		t.Fatal("recently updated entry must not be evicted")
	}
	if !syncDownloadExpired(&syncDownloadEntry{UpdatedAt: now.Add(-11 * time.Minute)}, now) {
		t.Fatal("entry without a connection signal keeps the old idle TTL")
	}
	live := make(chan struct{})
	if !syncDownloadExpired(&syncDownloadEntry{UpdatedAt: now.Add(-25 * time.Hour), ConnDone: live}, now) {
		t.Fatal("max idle cap applies even to live connections")
	}
}

func TestEvictExpiredSyncDownloads(t *testing.T) {
	now := time.Now()
	live := make(chan struct{})
	closed := make(chan struct{})
	close(closed)
	syncDownloadCacheMap.Store(syncDownloadKey(1, "ttl-live", "file"), &syncDownloadEntry{UpdatedAt: now.Add(-20 * time.Minute), ConnDone: live})
	syncDownloadCacheMap.Store(syncDownloadKey(1, "ttl-closed", "file"), &syncDownloadEntry{UpdatedAt: now, ConnDone: closed})
	defer syncDownloadCacheMap.Delete(syncDownloadKey(1, "ttl-live", "file"))
	defer syncDownloadCacheMap.Delete(syncDownloadKey(1, "ttl-closed", "file"))
	evictExpiredSyncDownloads(now)
	if _, ok := syncDownloadGet(1, "ttl-live", "file"); !ok {
		t.Fatal("live entry was evicted")
	}
	if _, ok := syncDownloadCacheMap.Load(syncDownloadKey(1, "ttl-closed", "file")); ok {
		t.Fatal("closed entry was kept")
	}
}

// 同一连接同一类型开始新一轮同步时，旧轮的下行条目必须被删除；其他连接、其他类型、当前轮不受影响。
func TestSyncDownloadDropStale(t *testing.T) {
	connA := make(chan struct{})
	connB := make(chan struct{})
	entries := map[string]*syncDownloadEntry{
		"drop-old_note":   {Context: "drop-old", TypeName: "note", ConnDone: connA},
		"drop-new_note":   {Context: "drop-new", TypeName: "note", ConnDone: connA},
		"drop-old_file":   {Context: "drop-old", TypeName: "file", ConnDone: connA},
		"drop-other_note": {Context: "drop-other", TypeName: "note", ConnDone: connB},
		"drop-nil_note":   {Context: "drop-nil", TypeName: "note"},
	}
	for k, e := range entries {
		syncDownloadCacheMap.Store(k, e)
	}
	t.Cleanup(func() {
		for k := range entries {
			syncDownloadCacheMap.Delete(k)
		}
	})

	syncDownloadDropStale(0, connA, "note", "drop-new")

	if _, ok := syncDownloadCacheMap.Load("drop-old_note"); ok {
		t.Fatal("old round entry of the same connection and type must be dropped")
	}
	for _, k := range []string{"drop-new_note", "drop-old_file", "drop-other_note", "drop-nil_note"} {
		if _, ok := syncDownloadCacheMap.Load(k); !ok {
			t.Fatalf("entry %s must be kept", k)
		}
	}

	// 无连接信号时不做任何清理
	syncDownloadDropStale(0, nil, "note", "drop-new")
	if _, ok := syncDownloadCacheMap.Load("drop-nil_note"); !ok {
		t.Fatal("nil connection signal must not drop anything")
	}
}

func TestSyncDownloadCompletionTTLAndUserIsolation(t *testing.T) {
	conn := make(chan struct{})
	ctx := t.Name()
	for _, uid := range []int64{1, 2} {
		e := newTestDownloadEntry(ctx, 1, 1)
		e.ConnDone = conn
		syncDownloadStore(uid, ctx, "note", e)
		defer syncDownloadDelete(uid, ctx, "note")
	}
	a, ok := syncDownloadGet(1, ctx, "note")
	b, ok2 := syncDownloadGet(2, ctx, "note")
	if !ok || !ok2 || a == b || a.UID != 1 || b.UID != 2 {
		t.Fatal("不同用户的同名上下文必须独立")
	}
	syncDownloadDropStale(1, conn, "note", "new")
	if _, ok := syncDownloadGet(2, ctx, "note"); !ok {
		t.Fatal("新一轮不能清掉另一用户的条目")
	}
	now := time.Now()
	b.mu.Lock()
	b.completedAt = now
	b.mu.Unlock()
	if syncDownloadExpired(b, now.Add(59*time.Second)) || !syncDownloadExpired(b, now.Add(61*time.Second)) {
		t.Fatal("已完成条目应只保留约 60 秒")
	}
}
