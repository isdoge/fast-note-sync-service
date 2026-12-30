package synccursor

import (
	"sync"
	"testing"
	"time"
)

// 没有在途写时水位为 now-1：下轮严格 > 查询把边界整毫秒纳入，不会漏掉与取样同一毫秒提交的行。
func TestBeforeRead_NoWriterIsNowMinusOne(t *testing.T) {
	before := time.Now().UnixMilli()
	got := BeforeRead(1)
	after := time.Now().UnixMilli()
	if got < before-1 || got > after-1 {
		t.Fatalf("无在途写时水位应在 [now-1, now'-1] 内，got=%d before=%d after=%d", got, before, after)
	}
}

// 有在途写时水位压到最早的在途写开始之前，而不是当前时间。
func TestBeforeRead_ActiveWriterPinsBoundary(t *testing.T) {
	done := BeginWrite(1)
	defer done()
	start := time.Now().UnixMilli()
	time.Sleep(3 * time.Millisecond)
	got := BeforeRead(1)
	now := time.Now().UnixMilli()
	if got >= start {
		t.Fatalf("有在途写时水位 %d 必须早于写开始 %d（now=%d）", got, start, now)
	}
	if got > now-3 {
		t.Fatalf("水位 %d 应被在途写压低，而非贴近 now=%d", got, now)
	}
}

// 多个在途写取最早的开始时间；晚登记的写不会抬高水位。
func TestBeforeRead_EarliestWriterWins(t *testing.T) {
	first := BeginWrite(1)
	defer first()
	time.Sleep(3 * time.Millisecond)
	second := BeginWrite(1)
	defer second()

	got := BeforeRead(1)
	now := time.Now().UnixMilli()
	if got > now-3 {
		t.Fatalf("两个在途写时水位 %d 应取最早开始时间，应明显早于 now=%d", got, now)
	}
}

// 释放后水位回到 now-1；重复调用 done 不得 panic 或把计数减穿。
func TestBeginWrite_ReleaseResetsBoundary(t *testing.T) {
	done := BeginWrite(1)
	time.Sleep(3 * time.Millisecond)
	done()
	done() // 幂等：重复释放必须安全

	// 释放后取样：水位至多比取样时刻晚 1 毫秒的跨度，不再被早先登记的写压低
	before := time.Now().UnixMilli()
	got := BeforeRead(1)
	after := time.Now().UnixMilli()
	if got < before-1 || got > after-1 {
		t.Fatalf("释放后水位 %d 应回到 [now-1, now'-1]，before=%d after=%d", got, before, after)
	}
	mu.Lock()
	left := len(active[1])
	mu.Unlock()
	if left != 0 {
		t.Fatalf("释放后 uid=1 仍残留 %d 个在途写", left)
	}
}

// 水位按 uid 隔离：其它用户的在途写不影响本用户。
func TestBeforeRead_IsolatedByUID(t *testing.T) {
	done := BeginWrite(2)
	defer done()
	time.Sleep(3 * time.Millisecond)

	got := BeforeRead(1)
	now := time.Now().UnixMilli()
	if got < now-2 {
		t.Fatalf("uid=1 水位 %d 不应受 uid=2 在途写影响（now=%d）", got, now)
	}
}

// 同一 uid 同一毫秒多次登记用计数合并；全部释放后 map 条目被清理，不会泄漏。
func TestBeginWrite_ConcurrentWritersReleaseCleanly(t *testing.T) {
	const n = 200
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			done := BeginWrite(1)
			BeforeRead(1)
			done()
		}()
	}
	wg.Wait()

	mu.Lock()
	left := len(active[1])
	mu.Unlock()
	if left != 0 {
		t.Fatalf("全部释放后 uid=1 仍残留 %d 个在途写", left)
	}
}
