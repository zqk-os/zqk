package goroutinelabels

import (
	"context"
	"errors"
	"runtime"
	"sync"
	"testing"
	"time"
)

func TestPool_StopUnblocksBlockedSubmitWithoutDeadlock(t *testing.T) {
	t.Parallel()

	budget := NewBudget(BudgetConfig{MaxTotal: 4})
	pool := NewPool(budget, "deadlock_test", "verify Stop cancels runCtx before submitMu.Lock", 1, 0)
	pool.Start(nil) //nolint:staticcheck // testing nil context guard

	workerBusy := make(chan struct{})
	releaseWorker := make(chan struct{})
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(releaseWorker) }) }
	t.Cleanup(release)

	// Occupy the single worker so p.work (unbuffered) cannot accept a second item.
	if err := pool.Submit(context.Background(), func(ctx context.Context) error {
		close(workerBusy)
		<-releaseWorker
		return nil
	}); err != nil {
		t.Fatalf("first Submit failed: %v", err)
	}
	<-workerBusy

	// Launch a second Submit that will block holding submitMu.RLock() waiting on p.work <- w.
	submitting := make(chan struct{})
	submitErrCh := make(chan error, 1)
	StartNamedGoroutine("goroutinelabels-test", "blocked-submit", func() {
		close(submitting)
		submitErrCh <- pool.Submit(context.Background(), func(ctx context.Context) error {
			return nil
		})
	})

	// Wait deterministically until the blocked Submit holds submitMu.RLock().
	<-submitting
	lockDeadline := time.Now().Add(3 * time.Second)
	for pool.submitMu.TryLock() {
		pool.submitMu.Unlock()
		if time.Now().After(lockDeadline) {
			t.Fatal("timed out waiting for blocked Submit to acquire submitMu.RLock")
		}
		runtime.Gosched()
	}

	// Call Stop() in a goroutine; Stop() MUST cancel runCtx before acquiring submitMu.Lock(),
	// otherwise blocked Submit never releases submitMu.RLock() and Stop() deadlocks forever.
	stopDone := make(chan struct{})
	StartNamedGoroutine("goroutinelabels-test", "stop-pool", func() {
		pool.Stop()
		close(stopDone)
	})

	select {
	case err := <-submitErrCh:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected blocked Submit to unblock with context.Canceled, got %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("deadlock: Pool.Stop failed to unblock concurrent Submit before acquiring submitMu.Lock")
	}

	release()
	select {
	case <-stopDone:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for Pool.Stop to finish")
	}
}

func TestPool_SubmitNilFunctionRejected(t *testing.T) {
	t.Parallel()

	pool := NewPool(nil, "nil_fn_test", "reject nil work fn", 1, 1)
	pool.Start(context.Background())
	defer pool.Stop()

	if err := pool.Submit(context.Background(), nil); err == nil {
		t.Fatal("expected Submit(nil fn) to return error")
	}
	if err := pool.SubmitNonBlocking(context.Background(), nil); err == nil {
		t.Fatal("expected SubmitNonBlocking(nil fn) to return error")
	}
}
