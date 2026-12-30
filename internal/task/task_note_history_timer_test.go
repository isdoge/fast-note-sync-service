package task

import (
	"sync/atomic"
	"testing"
	"time"

	"github.com/haierkeys/fast-note-sync-service/internal/app"
	"github.com/haierkeys/fast-note-sync-service/internal/service"
	servicemocks "github.com/haierkeys/fast-note-sync-service/internal/service/mocks"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
)

func newHistoryTaskForTest(svc service.NoteHistoryService) *NoteHistoryTask {
	a := app.NewTestApp(&app.Services{NoteHistoryService: svc})
	return &NoteHistoryTask{
		timers: make(map[string]*time.Timer),
		app:    a,
		logger: zap.NewNop(),
	}
}

// TestNoteHistoryTask_StaleCallbackKeepsNewTimer 验证定时器被重置后，迟到的旧回调
// 不会误删 map 中登记的新定时器；当前定时器触发后仍会正常清理自身。
func TestNoteHistoryTask_StaleCallbackKeepsNewTimer(t *testing.T) {
	processed := make(chan struct{}, 4)
	svc := new(servicemocks.MockNoteHistoryService)
	svc.On("ProcessDelay", mock.Anything, mock.Anything, mock.Anything).
		Run(func(mock.Arguments) { processed <- struct{}{} }).
		Return(nil)
	task := newHistoryTaskForTest(svc)

	key := "9_5"
	msg := service.NoteHistoryMsg{NoteID: 5, UID: 9}

	task.mu.Lock()
	task.scheduleTimerLocked(key, msg, 20*time.Millisecond)
	task.mu.Unlock()
	task.mu.Lock()
	task.scheduleTimerLocked(key, msg, 150*time.Millisecond)
	newTimer := task.timers[key]
	task.mu.Unlock()
	require.NotNil(t, newTimer)

	// 等待旧回调执行到 ProcessDelay。
	select {
	case <-processed:
	case <-time.After(2 * time.Second):
		t.Fatal("旧定时器回调未执行")
	}

	task.mu.Lock()
	current := task.timers[key]
	task.mu.Unlock()
	require.Equal(t, newTimer, current, "旧回调不应删除被重置后的新定时器")

	// 等待新定时器触发并完成清理。
	select {
	case <-processed:
	case <-time.After(2 * time.Second):
		t.Fatal("新定时器回调未执行")
	}
	task.mu.Lock()
	_, exists := task.timers[key]
	task.mu.Unlock()
	require.False(t, exists, "当前定时器触发后应移除自身记录")
}

// TestNoteHistoryTask_ImmediateTimersNoPointerRace 用立即触发的定时器覆盖
// curTimer 赋值与回调读取可能并发的窗口，配合 -race 验证无指针数据竞争。
func TestNoteHistoryTask_ImmediateTimersNoPointerRace(t *testing.T) {
	var processed atomic.Int32
	svc := new(servicemocks.MockNoteHistoryService)
	svc.On("ProcessDelay", mock.Anything, mock.Anything, mock.Anything).
		Run(func(mock.Arguments) { processed.Add(1) }).
		Return(nil)
	task := newHistoryTaskForTest(svc)

	msg := service.NoteHistoryMsg{NoteID: 5, UID: 9}
	const key = "9_5"
	for i := 0; i < 100; i++ {
		task.mu.Lock()
		task.scheduleTimerLocked(key, msg, 0)
		task.mu.Unlock()
		time.Sleep(time.Millisecond)
	}

	require.Eventually(t, func() bool {
		task.mu.Lock()
		empty := len(task.timers) == 0
		task.mu.Unlock()
		return empty && processed.Load() > 0
	}, 2*time.Second, 5*time.Millisecond, "所有立即触发的定时器都应完成处理并清理")
}
