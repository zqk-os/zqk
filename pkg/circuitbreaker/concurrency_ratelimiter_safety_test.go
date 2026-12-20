package circuitbreaker

import (
	"context"
	"testing"
	"time"
)

// nilContext is a nil context for calls that intentionally pass or clear a nil context.
var nilContext context.Context

func TestMapConcurrencyLimiter_UnderflowCancelledAndNilGuards(t *testing.T) {
	var nilLimiter *MapConcurrencyLimiter
	if err := nilLimiter.Acquire(context.Background(), "pkg/a"); err == nil {
		t.Fatal("expected error from nil MapConcurrencyLimiter.Acquire")
	}
	nilLimiter.Release("pkg/a")
	if nilLimiter.ShouldLimit("pkg/a") {
		t.Fatal("expected false from nil ShouldLimit")
	}
	if lim, inUse := nilLimiter.Snapshot("pkg/a"); lim != 0 || inUse != 0 {
		t.Fatalf("expected 0,0 from nil Snapshot, got %d,%d", lim, inUse)
	}

	limiter := NewConcurrencyLimiter(nil, 50*time.Millisecond).(*MapConcurrencyLimiter)
	if err := limiter.Acquire(nilContext, "pkg/a"); err == nil {
		t.Fatal("expected error for nil ctx in Acquire")
	}

	// Already-cancelled context must NOT acquire a free slot.
	cancelCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := limiter.Acquire(cancelCtx, "pkg/a"); err == nil {
		t.Fatal("expected error for cancelled ctx in Acquire")
	}
	if _, inUse := limiter.Snapshot("pkg/a"); inUse != 0 {
		t.Fatalf("expected 0 inUse after cancelled Acquire, got %d", inUse)
	}

	// Double-release must NOT drive inUse negative or inflate concurrency above limit=1.
	if err := limiter.Acquire(context.Background(), "pkg/b"); err != nil {
		t.Fatalf("Acquire failed: %v", err)
	}
	limiter.Release("pkg/b")
	limiter.Release("pkg/b")
	limiter.Release("pkg/b")
	if _, inUse := limiter.Snapshot("pkg/b"); inUse != 0 {
		t.Fatalf("expected inUse clamped at 0 after extra releases, got %d", inUse)
	}

	if err := limiter.Acquire(context.Background(), "pkg/b"); err != nil {
		t.Fatalf("Acquire after extra releases failed: %v", err)
	}
	// Second concurrent acquire must time out because limit is 1 (not inflated by negative inUse).
	if err := limiter.Acquire(context.Background(), "pkg/b"); err == nil {
		t.Fatal("expected second Acquire to fail with timeout when limit=1")
	}
	limiter.Release("pkg/b")
}

func TestFixedWindowLimiter_NilReceiverAndNilNowFunc(t *testing.T) {
	var nilFWL *FixedWindowLimiter
	if nilFWL.Allow("k") {
		t.Fatal("expected false from nil FixedWindowLimiter.Allow")
	}
	nilFWL.SetNowFunc(nil)

	fwl := NewFixedWindowLimiter(1, time.Minute)
	fwl.SetNowFunc(nil) // must fall back to time.Now instead of panicking
	if !fwl.Allow("k1") {
		t.Fatal("expected first Allow to succeed after SetNowFunc(nil)")
	}
	if fwl.Allow("k1") {
		t.Fatal("expected second Allow in same window to be rejected")
	}
}
