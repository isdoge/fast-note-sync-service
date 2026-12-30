package writequeue

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestManager_ExecuteSequential(t *testing.T) {
	manager := New(&Config{QueueCapacity: 10, WriteTimeout: time.Second}, nil)
	defer manager.Shutdown(context.Background())

	var counter atomic.Int32
	var sequentialCheck []int32

	// We submit 3 write jobs for the SAME identifier
	// Since write queue is per-user, they MUST execute one after another in FIFO
	err1 := manager.Execute(context.Background(), "user-1", func() error {
		sequentialCheck = append(sequentialCheck, counter.Add(1))
		return nil
	})
	assert.NoError(t, err1)

	err2 := manager.Execute(context.Background(), "user-1", func() error {
		sequentialCheck = append(sequentialCheck, counter.Add(1))
		return nil
	})
	assert.NoError(t, err2)

	assert.Equal(t, []int32{1, 2}, sequentialCheck)
}

func TestManager_MultipleUsers(t *testing.T) {
	manager := New(&Config{QueueCapacity: 10, WriteTimeout: time.Second}, nil)
	defer manager.Shutdown(context.Background())

	ch := make(chan bool, 2)

	// They don't block each other
	go func() {
		manager.Execute(context.Background(), "user-1", func() error {
			time.Sleep(50 * time.Millisecond)
			return nil
		})
		ch <- true
	}()

	go func() {
		manager.Execute(context.Background(), "user-2", func() error {
			time.Sleep(10 * time.Millisecond)
			return nil
		})
		ch <- true
	}()

	<-ch
	<-ch
	// It should reach here cleanly
}

func TestManager_Shutdown(t *testing.T) {
	manager := New(&Config{QueueCapacity: 10, WriteTimeout: time.Second}, nil)

	manager.Shutdown(context.Background())
	assert.True(t, manager.IsClosed())

	err := manager.Execute(context.Background(), "user-1", func() error { return nil })
	assert.Equal(t, ErrWriteQueueClosed, err)
}

func TestManager_NilContextTreatedAsBackground(t *testing.T) {
	manager := New(&Config{QueueCapacity: 4, WriteTimeout: time.Second}, nil)
	defer func() {
		require.NoError(t, manager.Shutdown(context.Background()))
	}()

	require.NoError(t, manager.Execute(nil, "user-1", func() error { return nil }))
}

func TestManager_ErrorPaths(t *testing.T) {
	manager := New(&Config{QueueCapacity: 4, WriteTimeout: time.Second, IdleTimeout: time.Hour}, nil)
	defer func() {
		require.NoError(t, manager.Shutdown(context.Background()))
	}()

	// Operation error is propagated to the caller.
	sentinel := errors.New("write failed")
	err := manager.Execute(context.Background(), "user-err", func() error { return sentinel })
	assert.ErrorIs(t, err, sentinel)

	// Cancelled context is rejected before enqueue.
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	err = manager.Execute(cancelled, "user-cancel", func() error { return nil })
	assert.ErrorIs(t, err, context.Canceled)

	// Deadline shorter than WriteTimeout is honoured.
	deadlineCtx, deadlineCancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer deadlineCancel()
	err = manager.Execute(deadlineCtx, "user-deadline", func() error {
		time.Sleep(100 * time.Millisecond)
		return nil
	})
	assert.ErrorIs(t, err, context.DeadlineExceeded)
}

func TestManager_QueueFullReturnsErrWriteQueueFull(t *testing.T) {
	manager := New(&Config{QueueCapacity: 1, WriteTimeout: 2 * time.Second, IdleTimeout: time.Hour}, nil)
	defer func() {
		require.NoError(t, manager.Shutdown(context.Background()))
	}()

	started := make(chan struct{})
	release := make(chan struct{})
	var ran atomic.Int32

	firstDone := make(chan error, 1)
	go func() {
		firstDone <- manager.Execute(context.Background(), "user-1", func() error {
			close(started)
			<-release
			ran.Add(1)
			return nil
		})
	}()
	<-started

	// Fill the single buffered slot behind the in-flight operation.
	queuedDone := make(chan error, 1)
	go func() {
		queuedDone <- manager.Execute(context.Background(), "user-1", func() error {
			ran.Add(1)
			return nil
		})
	}()
	require.Eventually(t, func() bool { return manager.QueuedCount("user-1") == 1 }, time.Second, time.Millisecond)

	err := manager.Execute(context.Background(), "user-1", func() error {
		ran.Add(1)
		return nil
	})
	assert.ErrorIs(t, err, ErrWriteQueueFull)

	close(release)
	require.NoError(t, <-firstDone)
	require.NoError(t, <-queuedDone)
	assert.Equal(t, int32(2), ran.Load())
}

func TestManager_TimeoutSemanticsAndWorkerRecovery(t *testing.T) {
	manager := New(&Config{QueueCapacity: 4, WriteTimeout: 100 * time.Millisecond, IdleTimeout: time.Hour}, nil)
	defer func() {
		require.NoError(t, manager.Shutdown(context.Background()))
	}()

	started := make(chan struct{})
	release := make(chan struct{})
	var runs atomic.Int32

	errCh := make(chan error, 1)
	go func() {
		errCh <- manager.Execute(context.Background(), "user-1", func() error {
			close(started)
			<-release
			runs.Add(1)
			return nil
		})
	}()
	<-started
	require.ErrorIs(t, <-errCh, ErrWriteTimeout)

	// The timed-out op still completes exactly once and the queue stays usable.
	close(release)
	require.Eventually(t, func() bool { return runs.Load() == 1 }, time.Second, time.Millisecond)

	require.NoError(t, manager.Execute(context.Background(), "user-1", func() error {
		runs.Add(1)
		return nil
	}))
	assert.Equal(t, int32(2), runs.Load())
}

func TestManager_CleanupSkipsInFlightAndQueuedOps(t *testing.T) {
	manager := New(&Config{
		QueueCapacity: 8,
		WriteTimeout:  2 * time.Second,
		IdleTimeout:   5 * time.Millisecond,
	}, nil)
	defer func() {
		require.NoError(t, manager.Shutdown(context.Background()))
	}()

	started := make(chan struct{})
	release := make(chan struct{})
	firstDone := make(chan error, 1)
	go func() {
		firstDone <- manager.Execute(context.Background(), "user-1", func() error {
			close(started)
			<-release
			return nil
		})
	}()
	<-started

	secondDone := make(chan error, 1)
	go func() {
		secondDone <- manager.Execute(context.Background(), "user-1", func() error {
			return nil
		})
	}()
	require.Eventually(t, func() bool { return manager.QueuedCount("user-1") == 1 }, time.Second, time.Millisecond)

	// Give cleanup multiple opportunities while one op is in flight and one queued.
	time.Sleep(20 * time.Millisecond)
	manager.doCleanup()
	assert.Equal(t, 1, manager.QueueCount())

	close(release)
	require.NoError(t, <-firstDone)
	require.NoError(t, <-secondDone)
	assert.Equal(t, 1, manager.QueueCount())

	// Same queue remains usable after the skipped cleanup attempts.
	require.NoError(t, manager.Execute(context.Background(), "user-1", func() error { return nil }))
}

func TestManager_QueueReuseAfterCleanup(t *testing.T) {
	manager := New(&Config{
		QueueCapacity: 8,
		WriteTimeout:  2 * time.Second,
		IdleTimeout:   5 * time.Millisecond,
	}, nil)
	defer func() {
		require.NoError(t, manager.Shutdown(context.Background()))
	}()

	require.NoError(t, manager.Execute(context.Background(), "user-1", func() error { return nil }))

	manager.mu.Lock()
	oldQueue := manager.queues["user-1"]
	manager.mu.Unlock()
	require.NotNil(t, oldQueue)

	// Wait for idle cleanup to mark the queue closed.
	require.Eventually(t, func() bool {
		manager.doCleanup()
		manager.mu.Lock()
		defer manager.mu.Unlock()
		return oldQueue.closed
	}, time.Second, 2*time.Millisecond)

	var ran atomic.Bool
	require.NoError(t, manager.Execute(context.Background(), "user-1", func() error {
		ran.Store(true)
		return nil
	}))
	assert.True(t, ran.Load())

	require.Eventually(t, func() bool {
		select {
		case <-oldQueue.doneCh:
			return true
		default:
			return false
		}
	}, time.Second, time.Millisecond)

	manager.mu.Lock()
	newQueue := manager.queues["user-1"]
	manager.mu.Unlock()
	require.NotNil(t, newQueue)
	assert.NotSame(t, oldQueue, newQueue)
	assert.False(t, newQueue.closed)
}

func TestManager_ExecuteWaitsForClosingQueueWorker(t *testing.T) {
	manager := New(&Config{
		QueueCapacity: 8,
		WriteTimeout:  2 * time.Second,
		IdleTimeout:   time.Hour,
	}, nil)
	defer func() {
		require.NoError(t, manager.Shutdown(context.Background()))
	}()

	firstStarted := make(chan struct{})
	releaseFirst := make(chan struct{})
	firstDone := make(chan error, 1)
	go func() {
		firstDone <- manager.Execute(context.Background(), "user-1", func() error {
			close(firstStarted)
			<-releaseFirst
			return nil
		})
	}()
	<-firstStarted

	// Simulate cleanup/shutdown marking the queue closed while its worker is
	// still running the in-flight op.
	manager.mu.Lock()
	oldQueue := manager.queues["user-1"]
	require.NotNil(t, oldQueue)
	oldQueue.closed = true
	oldQueue.stop()
	manager.mu.Unlock()

	var order []int
	var orderMu sync.Mutex
	secondDone := make(chan error, 1)
	go func() {
		secondDone <- manager.Execute(context.Background(), "user-1", func() error {
			orderMu.Lock()
			order = append(order, 2)
			orderMu.Unlock()
			return nil
		})
	}()

	// Replacement worker must not start while the old worker is still alive.
	time.Sleep(50 * time.Millisecond)
	orderMu.Lock()
	assert.Empty(t, order)
	orderMu.Unlock()

	orderMu.Lock()
	order = append(order, 1)
	orderMu.Unlock()
	close(releaseFirst)

	require.NoError(t, <-firstDone)
	require.NoError(t, <-secondDone)
	assert.Equal(t, []int{1, 2}, order)

	select {
	case <-oldQueue.doneCh:
	default:
		t.Fatal("old worker should have exited before replacement ran")
	}
}

func TestManager_ShutdownWaitsForInFlightAndQueuedOps(t *testing.T) {
	manager := New(&Config{QueueCapacity: 8, WriteTimeout: 2 * time.Second, IdleTimeout: time.Hour}, nil)

	started := make(chan struct{})
	release := make(chan struct{})
	var ran atomic.Int32

	firstDone := make(chan error, 1)
	go func() {
		firstDone <- manager.Execute(context.Background(), "user-1", func() error {
			close(started)
			<-release
			ran.Add(1)
			return nil
		})
	}()
	<-started

	secondDone := make(chan error, 1)
	go func() {
		secondDone <- manager.Execute(context.Background(), "user-1", func() error {
			ran.Add(1)
			return nil
		})
	}()
	require.Eventually(t, func() bool { return manager.QueuedCount("user-1") == 1 }, time.Second, time.Millisecond)

	shutdownDone := make(chan error, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		shutdownDone <- manager.Shutdown(ctx)
	}()

	// Shutdown must wait for the in-flight op.
	select {
	case err := <-shutdownDone:
		t.Fatalf("shutdown returned before in-flight op completed: %v", err)
	case <-time.After(50 * time.Millisecond):
	}

	close(release)
	require.NoError(t, <-firstDone)
	require.NoError(t, <-secondDone)
	require.NoError(t, <-shutdownDone)
	assert.Equal(t, int32(2), ran.Load())
}

func TestManager_ShutdownTimeoutThenCompletes(t *testing.T) {
	manager := New(&Config{QueueCapacity: 4, WriteTimeout: 5 * time.Second, IdleTimeout: time.Hour}, nil)

	started := make(chan struct{})
	release := make(chan struct{})
	opDone := make(chan error, 1)
	var ran atomic.Bool
	go func() {
		opDone <- manager.Execute(context.Background(), "user-1", func() error {
			close(started)
			<-release
			ran.Store(true)
			return nil
		})
	}()
	<-started

	timeoutCtx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	err := manager.Shutdown(timeoutCtx)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	assert.True(t, manager.IsClosed())

	// The in-flight caller observes shutdown cancellation, but the op itself still
	// finishes exactly once and a later Shutdown can wait for completion.
	require.ErrorIs(t, <-opDone, ErrWriteQueueClosed)
	close(release)
	require.Eventually(t, func() bool { return ran.Load() }, time.Second, time.Millisecond)
	require.NoError(t, manager.Shutdown(context.Background()))
	assert.Equal(t, 0, manager.QueueCount())
	assert.ErrorIs(t, manager.Execute(context.Background(), "user-1", func() error { return nil }), ErrWriteQueueClosed)
}

func TestManager_ShutdownIdempotentAndConcurrent(t *testing.T) {
	manager := New(&Config{QueueCapacity: 64, WriteTimeout: 5 * time.Second, IdleTimeout: time.Hour}, nil)

	var accepted atomic.Int32
	var completed atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for j := 0; j < 10; j++ {
				err := manager.Execute(context.Background(), fmt.Sprintf("user-%d", i%4), func() error {
					completed.Add(1)
					return nil
				})
				switch {
				case err == nil:
					accepted.Add(1)
				case errors.Is(err, ErrWriteQueueClosed):
				case errors.Is(err, ErrWriteQueueFull):
				default:
					t.Errorf("unexpected error: %v", err)
				}
			}
		}(i)
	}

	time.Sleep(time.Millisecond)

	var shutdownWg sync.WaitGroup
	for i := 0; i < 4; i++ {
		shutdownWg.Add(1)
		go func() {
			defer shutdownWg.Done()
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			assert.NoError(t, manager.Shutdown(ctx))
		}()
	}
	shutdownWg.Wait()
	wg.Wait()

	assert.True(t, manager.IsClosed())
	assert.Equal(t, 0, manager.QueueCount())
	assert.Equal(t, Metrics{QueueCapacity: 64, ActiveQueues: 0, IsClosed: true}, manager.GetMetrics())
	assert.Equal(t, accepted.Load(), completed.Load(), "every accepted op must execute exactly once before shutdown returns")

	// Subsequent calls remain safe no-ops.
	require.NoError(t, manager.Shutdown(context.Background()))
	assert.ErrorIs(t, manager.Execute(context.Background(), "user-1", func() error { return nil }), ErrWriteQueueClosed)
}

func TestManager_StressConcurrentExecuteCleanupAndSerialInvariant(t *testing.T) {
	manager := New(&Config{
		QueueCapacity: 256,
		WriteTimeout:  5 * time.Second,
		IdleTimeout:   2 * time.Millisecond,
	}, nil)
	defer func() {
		require.NoError(t, manager.Shutdown(context.Background()))
	}()

	const numKeys = 4
	const workersPerKey = 12
	const opsPerWorker = 40

	var activePerKey [numKeys]atomic.Int32
	var overlapDetected atomic.Bool
	var completedOps atomic.Int64
	var timeoutOps atomic.Int64

	stopCleanup := make(chan struct{})
	var cleanupWg sync.WaitGroup
	cleanupWg.Add(1)
	go func() {
		defer cleanupWg.Done()
		for {
			select {
			case <-stopCleanup:
				return
			default:
				manager.doCleanup()
				time.Sleep(200 * time.Microsecond)
			}
		}
	}()

	var wg sync.WaitGroup
	for k := 0; k < numKeys; k++ {
		keyIdx := k
		keyName := fmt.Sprintf("user-%d", keyIdx)
		for w := 0; w < workersPerKey; w++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for i := 0; i < opsPerWorker; i++ {
					err := manager.Execute(context.Background(), keyName, func() error {
						if activePerKey[keyIdx].Add(1) > 1 {
							overlapDetected.Store(true)
						}
						time.Sleep(50 * time.Microsecond)
						activePerKey[keyIdx].Add(-1)
						completedOps.Add(1)
						return nil
					})
					if err == ErrWriteTimeout {
						timeoutOps.Add(1)
					} else {
						assert.NoError(t, err)
					}
					if i%7 == 0 {
						// Give idle cleanup a chance to recycle the queue between bursts
						time.Sleep(3 * time.Millisecond)
					}
				}
			}()
		}
	}

	wg.Wait()
	close(stopCleanup)
	cleanupWg.Wait()

	assert.False(t, overlapDetected.Load(), "same-key operations ran concurrently, violating SQLite serial invariant")
	assert.Zero(t, timeoutOps.Load(), "writes must never time out due to TOCTOU with doCleanup")
	assert.Equal(t, int64(numKeys*workersPerKey*opsPerWorker), completedOps.Load())
}

func TestManager_StressConcurrentCleanupAndShutdown(t *testing.T) {
	for round := 0; round < 10; round++ {
		manager := New(&Config{
			QueueCapacity: 64,
			WriteTimeout:  2 * time.Second,
			IdleTimeout:   1 * time.Millisecond,
		}, nil)

		var wg sync.WaitGroup
		for i := 0; i < 16; i++ {
			key := fmt.Sprintf("key-%d", i%4)
			wg.Add(1)
			go func() {
				defer wg.Done()
				for j := 0; j < 20; j++ {
					err := manager.Execute(context.Background(), key, func() error {
						time.Sleep(100 * time.Microsecond)
						return nil
					})
					if err != nil && err != ErrWriteQueueClosed && err != ErrWriteQueueFull {
						t.Errorf("unexpected error: %v", err)
					}
				}
			}()
		}

		// Hammer doCleanup concurrently with Shutdown
		for i := 0; i < 4; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for j := 0; j < 20; j++ {
					manager.doCleanup()
					time.Sleep(100 * time.Microsecond)
				}
			}()
		}

		time.Sleep(3 * time.Millisecond)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		require.NoError(t, manager.Shutdown(ctx))
		cancel()

		wg.Wait()
		assert.True(t, manager.IsClosed())
		assert.Equal(t, 0, manager.QueueCount())
	}
}
