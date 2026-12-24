package graph

import (
	"context"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
)

func TestStateLocking(t *testing.T) {
	locker := NewMemoryStateLocker()
	ctx := context.Background()
	resourceID := "node-123"

	// Test 1: Basic Lock and Release
	release1, err := locker.Lock(ctx, resourceID, 2*time.Second, 1*time.Second)
	if err != nil {
		t.Fatalf("Failed to acquire lock: %v", err)
	}

	// Try acquiring again, should fail with timeout
	_, err = locker.Lock(ctx, resourceID, 2*time.Second, 500*time.Millisecond)
	if err != ErrLockTimeout {
		t.Fatalf("Expected ErrLockTimeout, got: %v", err)
	}

	// Release the lock
	err = release1()
	if err != nil {
		t.Fatalf("Failed to release lock: %v", err)
	}

	// Try acquiring again, should succeed
	release2, err := locker.Lock(ctx, resourceID, 2*time.Second, 1*time.Second)
	if err != nil {
		t.Fatalf("Failed to acquire lock after release: %v", err)
	}
	if err := release2(); err != nil {
		t.Fatalf("Failed to release lock: %v", err)
	}

	// Test 2: Orphan Lock Cleanup (Timeout gracefully)
	release3, err := locker.Lock(ctx, resourceID, 100*time.Millisecond, 1*time.Second)
	if err != nil {
		t.Fatalf("Failed to acquire lock: %v", err)
	}
	_ = release3 // intentionally do not release to simulate orphan

	// Wait deterministically for orphan lock expiration and re-acquisition
	var release4 func() error
	orphanDeadline := time.NewTimer(2 * time.Second)
	defer orphanDeadline.Stop()
	orphanPoll := time.NewTicker(10 * time.Millisecond)
	defer orphanPoll.Stop()
	for {
		var lerr error
		release4, lerr = locker.Lock(ctx, resourceID, 2*time.Second, 5*time.Millisecond)
		if lerr == nil {
			break
		}
		select {
		case <-orphanDeadline.C:
			t.Fatalf("Failed to acquire lock after previous orphan expired: %v", lerr)
		case <-orphanPoll.C:
		}
	}
	if err := release4(); err != nil {
		t.Fatalf("Failed to release lock: %v", err)
	}

	// Test 3: Concurrent Access
	var wg sync.WaitGroup
	var counter int

	for i := 0; i < 5; i++ {
		wg.Add(1)
		goroutinelabels.NewGoroutine("state_lock_test", "exercise concurrent state lock access").StartSimple(func() {
			defer wg.Done()
			for j := 0; j < 10; j++ {
				// Retry loop for the lock
				var release func() error
				var acqErr error
				for {
					release, acqErr = locker.Lock(ctx, resourceID, 2*time.Second, 100*time.Millisecond)
					if acqErr == nil {
						break
					}
					runtime.Gosched()
				}

				// Critical section
				curr := counter
				runtime.Gosched()
				counter = curr + 1

				if relErr := release(); relErr != nil {
					t.Errorf("Failed to release lock: %v", relErr)
				}
			}
		})
	}

	wg.Wait()

	if counter != 50 {
		t.Fatalf("Expected counter to be 50, but got %d (concurrent collision)", counter)
	}
}

func TestFencedStateLocking(t *testing.T) {
	locker := NewMemoryStateLocker().(FencedStateLocker)
	ctx := context.Background()
	resourceID := "fenced-res-42"

	// 1. Acquire lock with fence
	release, token1, err := locker.LockWithFence(ctx, resourceID, 200*time.Millisecond, 500*time.Millisecond)
	if err != nil {
		t.Fatalf("LockWithFence: %v", err)
	}
	if token1 <= 0 {
		t.Fatalf("expected positive fence token, got %d", token1)
	}

	// Token must be valid while lease is active
	if !locker.ValidateFence(resourceID, token1) {
		t.Fatalf("expected token %d to be valid", token1)
	}

	// 2. Wait deterministically for lease to expire
	fenceDeadline := time.NewTimer(2 * time.Second)
	defer fenceDeadline.Stop()
	fencePoll := time.NewTicker(10 * time.Millisecond)
	defer fencePoll.Stop()
	for locker.ValidateFence(resourceID, token1) {
		select {
		case <-fenceDeadline.C:
			t.Fatalf("expected token %d to be invalid after expiration", token1)
		case <-fencePoll.C:
		}
	}

	// Token must NOT be valid after expiration
	if locker.ValidateFence(resourceID, token1) {
		t.Fatalf("expected token %d to be invalid after expiration", token1)
	}
	if err := release(); err != nil {
		t.Fatalf("Failed to release expired lock: %v", err)
	}

	// 3. Acquire new lease - must receive strictly greater monotonic token
	release2, token2, err := locker.LockWithFence(ctx, resourceID, 200*time.Millisecond, 500*time.Millisecond)
	if err != nil {
		t.Fatalf("LockWithFence second: %v", err)
	}
	defer func() {
		if err := release2(); err != nil {
			t.Errorf("unexpected error: %v", err)
		}
	}()

	if token2 <= token1 {
		t.Fatalf("expected monotonic token token2 (%d) > token1 (%d)", token2, token1)
	}
	if !locker.ValidateFence(resourceID, token2) {
		t.Fatalf("expected token %d to be valid", token2)
	}
	// Old token remains invalid
	if locker.ValidateFence(resourceID, token1) {
		t.Fatalf("old token %d must not validate against new lease", token1)
	}
}
