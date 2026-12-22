package sync

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/testkit"
)

func TestMemorySyncProtocol_StaleReleaseDoesNotDeleteNewerHolder(t *testing.T) {
	p := NewMemorySyncProtocol()
	ctx := context.Background()

	releaseA, err := p.AcquireConsensusLock(ctx, "res-token", 15*time.Millisecond)
	if err != nil {
		t.Fatalf("holder A acquire failed: %v", err)
	}

	// Wait deterministically for holder A's lock to expire and holder B to acquire it.
	var releaseB func() error
	testkit.Eventually(t, 500*time.Millisecond, 5*time.Millisecond, func() bool {
		var lerr error
		releaseB, lerr = p.AcquireConsensusLock(ctx, "res-token", 5*time.Second)
		return lerr == nil
	})
	defer func() { _ = releaseB() }()

	// Stale release from holder A must NOT release holder B's active lock.
	if err := releaseA(); err != nil {
		t.Fatalf("stale release returned error: %v", err)
	}

	// Holder C must still see holder B's lock as active.
	if _, err := p.AcquireConsensusLock(ctx, "res-token", 5*time.Second); !errors.Is(err, ErrLockAcquisitionFailed) {
		t.Fatalf("expected ErrLockAcquisitionFailed while holder B holds lock, got %v", err)
	}
}

func TestMemorySyncProtocol_ContextCancellationAndInputValidation(t *testing.T) {
	p := NewMemorySyncProtocol()
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()

	if err := p.Sync(canceledCtx); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled from Sync, got %v", err)
	}
	if err := p.RegisterOperation(canceledCtx, SyncOperation{ID: "op1"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled from RegisterOperation, got %v", err)
	}
	if _, err := p.AcquireConsensusLock(canceledCtx, "res1", time.Second); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled from AcquireConsensusLock, got %v", err)
	}

	ctx := context.Background()
	if _, err := p.AcquireConsensusLock(ctx, "   ", time.Second); err == nil {
		t.Fatalf("expected error for blank resourceID")
	}
	if _, err := p.AcquireConsensusLock(ctx, "res1", 0); err == nil {
		t.Fatalf("expected error for zero ttl")
	}
	if _, err := p.AcquireConsensusLock(ctx, "res1", -time.Second); err == nil {
		t.Fatalf("expected error for negative ttl")
	}
}

func TestMemorySyncProtocol_DefensivePayloadCloneAndNilReceiver(t *testing.T) {
	p := NewMemorySyncProtocol().(*memorySyncProtocol)
	payload := map[string]any{"k": "original"}
	if err := p.RegisterOperation(context.Background(), SyncOperation{ID: "op1", Payload: payload}); err != nil {
		t.Fatalf("RegisterOperation failed: %v", err)
	}
	payload["k"] = "mutated"
	if got := p.operations[0].Payload["k"]; got != "original" {
		t.Fatalf("expected cloned payload to stay 'original', got %v", got)
	}

	var nilProto *memorySyncProtocol
	if err := nilProto.Sync(context.Background()); err == nil {
		t.Fatalf("expected error on nil receiver Sync")
	}
	if err := nilProto.RegisterOperation(context.Background(), SyncOperation{}); err == nil {
		t.Fatalf("expected error on nil receiver RegisterOperation")
	}
	if _, err := nilProto.AcquireConsensusLock(context.Background(), "res1", time.Second); err == nil {
		t.Fatalf("expected error on nil receiver AcquireConsensusLock")
	}
}
