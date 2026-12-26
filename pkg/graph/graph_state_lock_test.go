package graph_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/graph"
	"github.com/zqk-os/zqk/pkg/graph/provider"
)

func TestGraphStateLocker(t *testing.T) {
	ctx := context.Background()

	// Mock connection pool
	prov := provider.NewMockGraphProvider()
	pool, err := prov.CreatePool(ctx, provider.ConnectionConfig{MaxConns: 1})
	if err != nil {
		t.Fatalf("Failed to create mock pool: %v", err)
	}

	resourceID := "test-resource-123"
	locker1 := graph.NewGraphStateLocker(pool, "worker-1")
	locker2 := graph.NewGraphStateLocker(pool, "worker-2")

	t.Run("Basic Lock and Release", func(t *testing.T) {
		assertGraphBasicLockAndRelease(t, ctx, locker1, locker2, resourceID)
	})
	t.Run("Process Death / TTL Expiry", func(t *testing.T) {
		assertGraphTTLExpirySteal(t, ctx, locker1, locker2, resourceID)
	})
	t.Run("Context Cancellation Mid-Flight", func(t *testing.T) {
		assertGraphContextCancelMidFlight(t, ctx, locker1, locker2, resourceID)
	})
	t.Run("Concurrent Acquisition Race Condition", func(t *testing.T) {
		assertGraphConcurrentAcquisitionRace(t, ctx, locker1, locker2, resourceID)
	})
}

func mustAcquireGraphLock(t *testing.T, ctx context.Context, locker graph.StateLocker, resourceID string, ttl, wait time.Duration) func() error {
	t.Helper()
	release, err := locker.Lock(ctx, resourceID, ttl, wait)
	if err != nil {
		t.Fatalf("Failed to acquire lock: %v", err)
	}
	return release
}

func mustReleaseGraphLock(t *testing.T, release func() error) {
	t.Helper()
	if err := release(); err != nil {
		t.Fatalf("Failed to release lock: %v", err)
	}
}

func assertGraphBasicLockAndRelease(t *testing.T, ctx context.Context, locker1, locker2 graph.StateLocker, resourceID string) {
	t.Helper()
	release1 := mustAcquireGraphLock(t, ctx, locker1, resourceID, 2*time.Second, 1*time.Second)

	// Try acquiring with locker2, should fail with timeout
	_, err := locker2.Lock(ctx, resourceID, 2*time.Second, 500*time.Millisecond)
	if err != graph.ErrLockTimeout {
		t.Fatalf("Expected ErrLockTimeout, got: %v", err)
	}

	mustReleaseGraphLock(t, release1)
}

func assertGraphTTLExpirySteal(t *testing.T, ctx context.Context, locker1, locker2 graph.StateLocker, resourceID string) {
	t.Helper()
	// locker1 acquires lock with a very short TTL
	release1 := mustAcquireGraphLock(t, ctx, locker1, resourceID, 100*time.Millisecond, 1*time.Second)

	// Simulate process death (do not call release1)
	// locker2.Lock retries until TTL expires and steals the lock deterministically.
	release2, err := locker2.Lock(ctx, resourceID, 2*time.Second, 1*time.Second)
	if err != nil {
		t.Fatalf("Locker2 failed to steal expired lock: %v", err)
	}

	mustReleaseGraphLock(t, release2)

	// Calling release1 now might fail or succeed depending on implementation,
	// but locker2 successfully acquired it which is the antagonistic requirement.
	if relErr := release1(); relErr != nil {
		t.Logf("expired lock release returned expected/optional error: %v", relErr)
	}
}

func assertGraphContextCancelMidFlight(t *testing.T, ctx context.Context, locker1, locker2 graph.StateLocker, resourceID string) {
	t.Helper()
	release1 := mustAcquireGraphLock(t, ctx, locker1, resourceID, 2*time.Second, 1*time.Second)

	cancelCtx, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
	defer cancel()

	// Try acquiring with locker2, passing the context that will cancel
	_, err := locker2.Lock(cancelCtx, resourceID, 2*time.Second, 1*time.Second)
	if err != context.DeadlineExceeded && err != context.Canceled {
		t.Fatalf("Expected context timeout/cancellation, got: %v", err)
	}

	mustReleaseGraphLock(t, release1)
}

func assertGraphConcurrentAcquisitionRace(t *testing.T, ctx context.Context, locker1, locker2 graph.StateLocker, resourceID string) {
	t.Helper()
	errCh := make(chan error, 2)
	loserDone := make(chan struct{})
	var loserOnce sync.Once
	signalLoser := func() { loserOnce.Do(func() { close(loserDone) }) }

	acquireAndHoldUntilLoserTimesOut := func(runCtx context.Context, locker graph.StateLocker) {
		release, err := locker.Lock(runCtx, resourceID, 2*time.Second, 500*time.Millisecond)
		if err == nil {
			select {
			case <-loserDone:
			case <-time.After(2 * time.Second):
			}
			if relErr := release(); relErr != nil {
				t.Errorf("Failed to release lock: %v", relErr)
			}
		} else {
			signalLoser()
		}
		errCh <- err
	}

	// Both try to acquire at the same time
	goroutinelabels.NewGoroutine("graph_state_lock_race_1", "contend for graph state lock (worker-1)").StartSimple(func() {
		acquireAndHoldUntilLoserTimesOut(ctx, locker1)
	})
	goroutinelabels.NewGoroutine("graph_state_lock_race_2", "contend for graph state lock (worker-2)").StartSimple(func() {
		acquireAndHoldUntilLoserTimesOut(ctx, locker2)
	})

	err1 := <-errCh
	err2 := <-errCh

	// One should succeed, one should get a timeout
	if (err1 == nil && err2 == graph.ErrLockTimeout) || (err2 == nil && err1 == graph.ErrLockTimeout) {
		return
	}
	t.Fatalf("Expected one success and one timeout, got: err1=%v, err2=%v", err1, err2)
}
