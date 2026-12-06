package graph

import (
	"context"
	"testing"
	"time"
)

func TestGraphLock_NilReceiverAndNilPoolSafe(t *testing.T) {
	var nilLock *GraphLock
	if nilLock.IsLocked() {
		t.Fatalf("expected nil GraphLock.IsLocked() == false")
	}
	if _, err := nilLock.TryLock(context.Background()); err == nil {
		t.Fatalf("expected error on nil GraphLock.TryLock")
	}
	if err := nilLock.Unlock(context.Background()); err == nil {
		t.Fatalf("expected error on nil GraphLock.Unlock")
	}
	if err := nilLock.LockWithTimeout(context.Background(), 10*time.Millisecond); err == nil {
		t.Fatalf("expected error on nil GraphLock.LockWithTimeout")
	}

	uninit := NewGraphLock(nil, "res-1", "owner-1")
	if _, err := uninit.TryLock(context.Background()); err == nil {
		t.Fatalf("expected error on nil pool TryLock")
	}
	if err := uninit.Unlock(context.Background()); err == nil {
		t.Fatalf("expected error on nil pool Unlock")
	}
	if err := uninit.LockWithTimeout(context.Background(), 10*time.Millisecond); err == nil {
		t.Fatalf("expected error on nil pool LockWithTimeout")
	}
}
