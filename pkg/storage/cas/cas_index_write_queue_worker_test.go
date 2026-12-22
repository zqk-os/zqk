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

// TestListingIndexWriteQueue_ClosedFlagRaceWithCanReuse verifies F-CONC-012 residual:
// Shutdown writes iq.closed under sendMu while canReuseQueue/getOrCreateQueue may read
// isClosedOrClosing without that lock. Under -race this must stay clean.
func TestListingIndexWriteQueue_ClosedFlagRaceWithCanReuse(t *testing.T) {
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

	// Seed a live per-kind queue so Shutdown has a closed-flag write target.
	if _, err := q.EnqueueInternal("goal", "GOAL-SEED", "h", "", "", cas, nil, false, false); err != nil {
		t.Fatalf("seed enqueue: %v", err)
	}

	var seeded *indexQueue
	if err := concurrency.RunInRLockWithLogger(&q.mu, locknames.LockNameListingIndexGetQueue, nil, func() error {
		seeded = q.queues["goal"]
		return nil
	}); err != nil {
		t.Fatalf("lookup seeded queue: %v", err)
	}
	if seeded == nil {
		t.Fatal("expected seeded goal queue")
	}

	var wg sync.WaitGroup
	start := make(chan struct{})
	const readers = 16
	for range readers {
		goroutinelabels.NewGoroutine("cas_test_closed_reuse_reader", "hammer canReuseQueue during Shutdown closed write").
			WithWaitGroup(&wg).
			StartSimple(func() {
				<-start
				for range 500 {
					_ = q.canReuseQueue(seeded)
					_ = seeded.isClosedOrClosing()
					_ = q.getOrCreateQueue("goal", cas)
				}
			})
	}
	goroutinelabels.NewGoroutine("cas_test_closed_reuse_shutdown", "Shutdown writes closed under sendMu").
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
	waitDeadline := time.NewTimer(2 * time.Second)
	defer waitDeadline.Stop()
	waitPoll := time.NewTicker(5 * time.Millisecond)
	defer waitPoll.Stop()
	for iq.pendingItems.Load() < 4 {
		select {
		case <-waitDeadline.C:
			t.Fatalf("timed out waiting for blocked senders to enter select; pendingItems=%d", iq.pendingItems.Load())
		case <-waitPoll.C:
		}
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

	waitDeadline := time.NewTimer(2 * time.Second)
	defer waitDeadline.Stop()
	waitPoll := time.NewTicker(5 * time.Millisecond)
	defer waitPoll.Stop()
	for iq.pendingItems.Load() < 2 {
		select {
		case <-waitDeadline.C:
			t.Fatalf("timed out waiting for blocked sender; pendingItems=%d", iq.pendingItems.Load())
		case <-waitPoll.C:
		}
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

// TestListingIndexWriteQueue_SharedQueueReplacesCancelledPerKindQueueAfterDrain verifies that
// draining a shared ListingIndexWriteQueue (SkipShutdownCoordinatorCheck == false) without global
// shutdown allows subsequent operations to re-establish a live per-kind queue.
func TestListingIndexWriteQueue_SharedQueueReplacesCancelledPerKindQueueAfterDrain(t *testing.T) {
	t.Parallel()

	tmpRoot := t.TempDir()
	q := NewListingIndexWriteQueue()
	q.SetProjectRoot(tmpRoot)
	defer func() { _ = q.Shutdown() }()

	idx := &filecas.IDIndex{
		Version:  "1",
		Kind:     "policy",
		Mappings: map[string]string{},
		FilePath: filepath.Join(tmpRoot, ".zqk", "process", "policies", "policy_index.yaml"),
	}
	cas := filecas.NewContentAddressableStorageWithIndex(idx)

	done1, err := q.EnqueueUpdateWithCallback("policy", "POL-1", "h1", cas)
	if err != nil {
		t.Fatalf("first EnqueueUpdateWithCallback failed: %v", err)
	}
	select {
	case err := <-done1:
		if err != nil {
			t.Fatalf("first update failed: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for first update")
	}

	drainCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := q.Drain(drainCtx); err != nil {
		t.Fatalf("Drain failed: %v", err)
	}

	done2, err := q.EnqueueUpdateWithCallback("policy", "POL-2", "h2", cas)
	if err != nil {
		t.Fatalf("second EnqueueUpdateWithCallback after Drain failed: %v", err)
	}
	select {
	case err := <-done2:
		if err != nil {
			t.Fatalf("second update failed: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for second update")
	}
}

// TestListingIndexWriteQueue_EnqueueAfterInitiateShutdown_AllowsNonBlockingSend verifies that
// queue.ctx cancellation alone (InitiateShutdown) must not reject non-blocking enqueues.
// Coordinator.IsShutdownInitiated is the refuse gate; ZQK_TEST_ROOT suppresses it, and CLI
// demote/promote multi-hop updates must still succeed after registered queues are cancelled.
func TestListingIndexWriteQueue_EnqueueAfterInitiateShutdown_AllowsNonBlockingSend(t *testing.T) {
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

	if _, err := q.EnqueueInternal("goal", "GOAL-BEFORE", "h", "", "", cas, nil, false, false); err != nil {
		t.Fatalf("initial enqueue failed: %v", err)
	}
	var cancelledQueue *indexQueue
	if err := concurrency.RunInRLockWithLogger(&q.mu, locknames.LockNameListingIndexGetQueue, nil, func() error {
		cancelledQueue = q.queues["goal"]
		return nil
	}); err != nil {
		t.Fatalf("lookup queue: %v", err)
	}
	if cancelledQueue == nil {
		t.Fatal("expected goal queue after initial enqueue")
	}
	if err := q.InitiateShutdown(); err != nil {
		t.Fatalf("InitiateShutdown failed: %v", err)
	}
	if cancelledQueue.ctx.Err() == nil {
		t.Fatal("expected queue ctx cancelled after InitiateShutdown")
	}
	if _, err := q.EnqueueInternal("goal", "GOAL-AFTER-CANCEL", "h", "", "", cas, nil, false, false); err != nil {
		t.Fatalf("non-blocking enqueue after InitiateShutdown must succeed when channel is open, got: %v", err)
	}
	if err := q.Shutdown(); err != nil {
		t.Fatalf("Shutdown failed: %v", err)
	}
	if !cancelledQueue.isClosedOrClosing() {
		t.Fatal("expected prior kind queue closed after Shutdown")
	}
}
