package sync

import (
	"context"
	"testing"
	"time"
)

func TestHiveMindSynchronizer_NilGuardsNonPositiveIntervalAndDoubleStart(t *testing.T) {
	// Nil receiver guards must not panic.
	var nilSync *HiveMindSynchronizer
	nilSync.Start(nil, 0) //nolint:staticcheck // intentional nil-context safety test
	nilSync.Stop()
	if err := nilSync.SyncNow(nil); err == nil { //nolint:staticcheck // intentional nil-context safety test
		t.Fatal("expected error from nilSync.SyncNow")
	}

	// Missing dependencies must return error instead of panicking.
	s := NewHiveMindSynchronizer(nil, nil, nil)
	if err := s.SyncNow(context.Background()); err == nil {
		t.Fatal("expected error when dependencies are nil")
	}

	// Non-positive interval and nil context must not panic; double Start and Stop must be race-free.
	s.Start(nil, 0) //nolint:staticcheck // intentional nil-context safety test
	s.Start(context.Background(), -5*time.Millisecond)
	s.Stop()
	s.Stop()

	// Cancelled context must short-circuit SyncNow.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	s2 := NewHiveMindSynchronizer(nil, nil, nil)
	if err := s2.SyncNow(ctx); err == nil {
		t.Fatal("expected error on cancelled context")
	}
}
