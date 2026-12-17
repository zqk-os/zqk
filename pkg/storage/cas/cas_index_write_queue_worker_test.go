package cas

import (
	"context"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/concurrency"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/storage/filecas"
	"github.com/zqk-os/zqk/pkg/storage/locknames"
)

func TestCASIndexWriteQueueWorker_ShutdownPropagatesFinalBatchError(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// A directory cannot be replaced by the index file's atomic rename, forcing
	// processBatch to fail without relying on platform-specific permissions.
	indexPath := t.TempDir()
	idx := &filecas.IDIndex{
		Version:  "1",
		Kind:     "criteria",
		Mappings: map[string]string{},
		FilePath: indexPath,
	}
	cas := filecas.NewContentAddressableStorageWithIndex(idx)
	done := make(chan error, 1)
	queue := make(chan *indexUpdateRequest, 1)
	queue <- &indexUpdateRequest{
		objectID:  "CRIT-SHUTDOWN-ERROR",
		hash:      "expected-hash",
		done:      done,
		startedAt: time.Now(),
	}
	close(queue)

	iq := &indexQueue{
		kind:      "criteria",
		queue:     queue,
		cas:       cas,
		batchSize: 10,
		timeout:   time.Hour,
		ctx:       ctx,
	}
	iq.startWorker()

	select {
	case err := <-done:
		if err == nil {
			t.Fatal("expected final batch persistence error, got nil")
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for final batch completion")
	}
}

func TestListingIndexWriteQueue_ConcurrentEnqueueAndShutdownNoPanic(t *testing.T) {
	t.Parallel()

	const (
		concurrentEnqueuers = 8
		enqueuesPerWorker   = 10
	)

	tmpRoot := t.TempDir()
	q := NewListingIndexWriteQueueForTest()
	q.SetProjectRoot(tmpRoot)
	idx := &filecas.IDIndex{
		Version:  "1",
		Kind:     "goal",
		Mappings: map[string]string{},
		FilePath: filepath.Join(tmpRoot, ".zqk", "process", "goals", "goal_index.yaml"),
	}
	cas := filecas.NewContentAddressableStorageWithIndex(idx)

	var wg sync.WaitGroup
	start := make(chan struct{})
	for range concurrentEnqueuers {
		goroutinelabels.NewGoroutine("cas_test_enqueue_race", "concurrently enqueue index updates during shutdown").
			WithWaitGroup(&wg).
			StartSimple(func() {
				<-start
				for range enqueuesPerWorker {
					_, _ = q.EnqueueInternal("goal", "GOAL-RACE-1", "hash-1", "", "", cas, nil, false, false)
				}
			})
	}

	goroutinelabels.NewGoroutine("cas_test_shutdown_race", "shutdown listing index write queue concurrently").
		WithWaitGroup(&wg).
		StartSimple(func() {
			<-start
			_ = q.Shutdown()
		})

	close(start)
	wg.Wait()
	_ = q.Shutdown()
}

// TestListingIndexWriteQueue_FullChannelDuringShutdown_NoDeadlock verifies F-CONC-012:
// blocked EnqueueInternalWithContext senders (both with and without caller ctx) on a full channel
// must not deadlock Shutdown() on sendMu.Lock().
func TestListingIndexWriteQueue_FullChannelDuringShutdown_NoDeadlock(t *testing.T) {
	t.Parallel()

	tmpRoot := t.TempDir()
	q := NewListingIndexWriteQueueForTest()
	q.SetProjectRoot(tmpRoot)

	idx := &filecas.IDIndex{
		Version:  "1",
		Kind:     "goal",
		Mappings: map[string]string{},
		FilePath: filepath.Join(tmpRoot, ".zqk", "process", "goals", "goal_index.yaml"),
	}
	cas := filecas.NewContentAddressableStorageWithIndex(idx)

	qCtx, qCancel := context.WithCancel(context.Background())
	defer qCancel()

	iq := &indexQueue{
		parentQueue: q,
		kind:        "goal",
		queue:       make(chan *indexUpdateRequest, 2),
		cas:         cas,
		batchSize:   10,
		timeout:     time.Hour,
		ctx:         qCtx,
		cancel:      qCancel,
		wgManager:   GlobalNewWaitGroupManager(),
		queueID:     "cas_index_queue_full_shutdown_test",
	}
	// Mark workerRunning=1 without a draining worker so the channel stays full.
	iq.workerRunning.Store(1)

	if err := concurrency.RunInLockWithLogger(&q.mu, locknames.LockNameListingIndexCreateQueue, nil, func() error {
		q.queues["goal"] = iq
		return nil
	}); err != nil {
		t.Fatalf("failed to register queue: %v", err)
	}

	// Fill channel capacity (2/2).
	for i := range 2 {
		if _, err := q.EnqueueInternal("goal", "GOAL-FILL-"+string(rune('A'+i)), "h", "", "", cas, nil, false, false); err != nil {
			t.Fatalf("fill enqueue %d failed: %v", i, err)
		}
	}

	var blockedWg sync.WaitGroup
	var errCount atomic.Int32

	// 1) Blocked enqueue with non-nil caller context.
	goroutinelabels.NewGoroutine("cas_test_blocked_enqueue_ctx", "block on full channel with caller ctx").
		WithWaitGroup(&blockedWg).
		StartSimple(func() {
			_, err := q.EnqueueInternalWithContext(context.Background(), "goal", "GOAL-BLOCK-CTX", "h", "", "", cas, nil, false, false)
			if err != nil {
				errCount.Add(1)
			}
		})

	// 2) Blocked enqueue with nil caller context.
	goroutinelabels.NewGoroutine("cas_test_blocked_enqueue_nil", "block on full channel with nil ctx").
		WithWaitGroup(&blockedWg).
		StartSimple(func() {
			_, err := q.EnqueueInternal("goal", "GOAL-BLOCK-NIL", "h", "", "", cas, nil, false, false)
			if err != nil {
				errCount.Add(1)
			}
		})

	// Wait deterministically until both blocked senders have incremented pendingItems (2 + 2 = 4).
	deadline := time.Now().Add(2 * time.Second)
	for iq.pendingItems.Load() < 4 {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for blocked senders to enter select; pendingItems=%d", iq.pendingItems.Load())
		}
		time.Sleep(5 * time.Millisecond)
	}

	shutdownDone := make(chan error, 1)
	goroutinelabels.NewGoroutine("cas_test_shutdown_full", "shutdown queue with full channel senders").
		StartSimple(func() {
			shutdownDone <- q.Shutdown()
		})

	select {
	case err := <-shutdownDone:
		if err != nil {
			t.Fatalf("Shutdown failed: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Shutdown deadlocked while senders were blocked on full channel")
	}

	blockedWg.Wait()
	if errCount.Load() != 2 {
		t.Fatalf("expected both blocked enqueues to fail cleanly on shutdown, got errCount=%d", errCount.Load())
	}
	if got := iq.pendingItems.Load(); got != 2 {
		t.Fatalf("expected pendingItems rolled back to 2 buffered items, got %d", got)
	}
}

// TestListingIndexWriteQueue_FullChannelDuringDrain_NoDeadlock verifies F-CONC-012:
// InitiateShutdown/Drain unblocks senders waiting on a full channel via iq.ctx.Done().
func TestListingIndexWriteQueue_FullChannelDuringDrain_NoDeadlock(t *testing.T) {
	t.Parallel()

	tmpRoot := t.TempDir()
	q := NewListingIndexWriteQueueForTest()
	q.SetProjectRoot(tmpRoot)

	idx := &filecas.IDIndex{
		Version:  "1",
		Kind:     "goal",
		Mappings: map[string]string{},
		FilePath: filepath.Join(tmpRoot, ".zqk", "process", "goals", "goal_index.yaml"),
	}
	cas := filecas.NewContentAddressableStorageWithIndex(idx)

	qCtx, qCancel := context.WithCancel(context.Background())
	defer qCancel()

	iq := &indexQueue{
		parentQueue: q,
		kind:        "goal",
		queue:       make(chan *indexUpdateRequest, 1),
		cas:         cas,
		batchSize:   10,
		timeout:     time.Hour,
		ctx:         qCtx,
		cancel:      qCancel,
		wgManager:   GlobalNewWaitGroupManager(),
		queueID:     "cas_index_queue_full_drain_test",
	}
	iq.workerRunning.Store(1)

	if err := concurrency.RunInLockWithLogger(&q.mu, locknames.LockNameListingIndexCreateQueue, nil, func() error {
		q.queues["goal"] = iq
		return nil
	}); err != nil {
		t.Fatalf("failed to register queue: %v", err)
	}

	if _, err := q.EnqueueInternal("goal", "GOAL-FILL-1", "h", "", "", cas, nil, false, false); err != nil {
		t.Fatalf("fill enqueue failed: %v", err)
	}

	var blockedWg sync.WaitGroup
	var errCount atomic.Int32
	goroutinelabels.NewGoroutine("cas_test_drain_blocked_ctx", "block on full channel with ctx").
		WithWaitGroup(&blockedWg).
		StartSimple(func() {
			_, err := q.EnqueueInternalWithContext(context.Background(), "goal", "GOAL-DRAIN-CTX", "h", "", "", cas, nil, false, false)
			if err != nil {
				errCount.Add(1)
			}
		})

	deadline := time.Now().Add(2 * time.Second)
	for iq.pendingItems.Load() < 2 {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for blocked sender; pendingItems=%d", iq.pendingItems.Load())
		}
		time.Sleep(5 * time.Millisecond)
	}

	drainCtx, drainCancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer drainCancel()
	if err := q.Drain(drainCtx); err != nil {
		t.Fatalf("Drain failed: %v", err)
	}

	doneWait := make(chan struct{})
	goroutinelabels.NewGoroutine("cas_test_wait_blocked", "wait for blocked sender").
		WithCleanup(func() { close(doneWait) }).
		StartSimple(func() { blockedWg.Wait() })

	select {
	case <-doneWait:
	case <-time.After(3 * time.Second):
		t.Fatal("blocked sender did not unblock on Drain/InitiateShutdown")
	}

	if errCount.Load() != 1 {
		t.Fatalf("expected blocked enqueue to return error on Drain, got %d", errCount.Load())
	}
	if got := iq.pendingItems.Load(); got != 1 {
		t.Fatalf("expected pendingItems rolled back to 1 buffered item, got %d", got)
	}
}
