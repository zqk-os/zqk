package lifecycle

import (
	"testing"
)

func TestLookupLatestWALStatus_TracksTransitionsAndRefreshesCache(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	defer InvalidateWALStatusCache(root)

	// Missing WAL returns found=false, err=nil.
	if st, found, err := LookupLatestWALStatus(root, "goal", "GOAL-1917-001"); err != nil || found || st != "" {
		t.Fatalf("expected empty lookup before WAL exists, got status=%q found=%v err=%v", st, found, err)
	}

	// Empty inputs return found=false, err=nil.
	if st, found, err := LookupLatestWALStatus("", "goal", "GOAL-1917-001"); err != nil || found || st != "" {
		t.Fatalf("expected empty lookup for blank root, got status=%q found=%v err=%v", st, found, err)
	}

	wal, err := NewLifecycleEventWAL(root)
	if err != nil {
		t.Fatalf("NewLifecycleEventWAL: %v", err)
	}
	defer func() { _ = wal.Close() }()

	if err := wal.Append(&LifecycleEvent{
		EventType:  EventTypeStatusTransition,
		Kind:       "goal",
		ID:         "GOAL-1917-001",
		FromStatus: "conceptual",
		ToStatus:   "active",
	}); err != nil {
		t.Fatalf("Append initial transition: %v", err)
	}
	if err := wal.Sync(); err != nil {
		t.Fatalf("Sync: %v", err)
	}

	st, found, err := LookupLatestWALStatus(root, "goal", "GOAL-1917-001")
	if err != nil || !found || st != "active" {
		t.Fatalf("expected status=active found=true err=nil, got status=%q found=%v err=%v", st, found, err)
	}

	// Non-status_transition events do not overwrite the latest status.
	if err := wal.Append(&LifecycleEvent{
		EventType:  EventTypeReferenceLinked,
		Kind:       "goal",
		ID:         "GOAL-1917-001",
		TargetKind: "requirement",
		TargetID:   "REQ-1917-001",
	}); err != nil {
		t.Fatalf("Append ref event: %v", err)
	}
	if err := wal.Sync(); err != nil {
		t.Fatalf("Sync: %v", err)
	}

	st, found, err = LookupLatestWALStatus(root, "goal", "GOAL-1917-001")
	if err != nil || !found || st != "active" {
		t.Fatalf("expected status=active after reference_linked, got status=%q found=%v err=%v", st, found, err)
	}

	// Subsequent legitimate transition updates the cached lookup.
	if err := wal.Append(&LifecycleEvent{
		EventType:  EventTypeStatusTransition,
		Kind:       "goal",
		ID:         "GOAL-1917-001",
		FromStatus: "active",
		ToStatus:   "complete",
	}); err != nil {
		t.Fatalf("Append complete transition: %v", err)
	}
	if err := wal.Sync(); err != nil {
		t.Fatalf("Sync: %v", err)
	}

	st, found, err = LookupLatestWALStatus(root, "goal", "GOAL-1917-001")
	if err != nil || !found || st != "complete" {
		t.Fatalf("expected status=complete after WAL update, got status=%q found=%v err=%v", st, found, err)
	}

	fullState, found, err := LookupLatestWALState(root, "goal", "GOAL-1917-001")
	if err != nil || !found {
		t.Fatalf("LookupLatestWALState: found=%v err=%v", found, err)
	}
	if fullState.Status != "complete" || fullState.Timestamp.IsZero() {
		t.Fatalf("expected status=complete with non-zero timestamp, got %+v", fullState)
	}
}
