package sync

import (
	"context"
	"testing"
	"time"
)

func TestMemorySyncProtocol_StaleReleaseDoesNotEvictNewOwnerAndGuards(t *testing.T) {
	p := NewMemorySyncProtocol()
	ctx := context.Background()

	if _, err := p.AcquireConsensusLock(ctx, "   ", time.Second); err == nil {
		t.Fatal("expected error for blank resourceID")
	}
	if _, err := p.AcquireConsensusLock(ctx, "res-a", 0); err == nil {
		t.Fatal("expected error for non-positive TTL")
	}

	cancelCtx, cancel := context.WithCancel(ctx)
	cancel()
	if err := p.Sync(cancelCtx); err == nil {
		t.Fatal("expected error for cancelled ctx in Sync")
	}
	if err := p.RegisterOperation(cancelCtx, SyncOperation{ID: "op1"}); err == nil {
		t.Fatal("expected error for cancelled ctx in RegisterOperation")
	}
	if _, err := p.AcquireConsensusLock(cancelCtx, "res-a", time.Second); err == nil {
		t.Fatal("expected error for cancelled ctx in AcquireConsensusLock")
	}

	// Holder A acquires with short TTL, expires, then Holder B acquires.
	releaseA, err := p.AcquireConsensusLock(ctx, "res-fence", 15*time.Millisecond)
	if err != nil {
		t.Fatalf("Holder A AcquireConsensusLock failed: %v", err)
	}
	time.Sleep(25 * time.Millisecond)

	releaseB, err := p.AcquireConsensusLock(ctx, "res-fence", 5*time.Second)
	if err != nil {
		t.Fatalf("Holder B AcquireConsensusLock after expiry failed: %v", err)
	}

	// Holder A's stale release must NOT release Holder B's active lock.
	if err := releaseA(); err != nil {
		t.Fatalf("Holder A release failed: %v", err)
	}
	if _, err := p.AcquireConsensusLock(ctx, "res-fence", time.Second); err != ErrLockAcquisitionFailed {
		t.Fatalf("expected Holder B lock to remain active after stale releaseA, got %v", err)
	}

	// Holder B releasing its own lock frees the resource.
	if err := releaseB(); err != nil {
		t.Fatalf("Holder B release failed: %v", err)
	}
	releaseC, err := p.AcquireConsensusLock(ctx, "res-fence", time.Second)
	if err != nil {
		t.Fatalf("Holder C AcquireConsensusLock after releaseB failed: %v", err)
	}
	_ = releaseC()
}
