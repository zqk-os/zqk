package lifecycle

import (
	"testing"
	"time"
)

func TestLifecycleEventWAL_TailCursor_SkipsHistoricalAndDeliversLive(t *testing.T) {
	dir := t.TempDir()
	wal, err := NewLifecycleEventWAL(dir)
	if err != nil {
		t.Fatalf("NewLifecycleEventWAL: %v", err)
	}
	defer func() {
		if closeErr := wal.Close(); closeErr != nil {
			t.Logf("wal close: %v", closeErr)
		}
	}()

	// Write 10 historical events before tailing begins.
	for i := 0; i < 10; i++ {
		if err := wal.Append(&LifecycleEvent{
			ID:        "BLI-hist",
			Kind:      "backlog_item",
			EventType: EventTypeReferenceLinked,
			Ts:        time.Now().Add(-72 * time.Hour),
		}); err != nil {
			t.Fatalf("Append historical %d: %v", i, err)
		}
	}
	if err := wal.Sync(); err != nil {
		t.Fatalf("Sync historical: %v", err)
	}

	cursor := wal.TailCursor()
	if cursor.Offset <= 0 {
		t.Fatalf("expected positive TailCursor.Offset, got %d", cursor.Offset)
	}
	if cursor.Seq != 10 {
		t.Fatalf("expected TailCursor.Seq=10, got %d", cursor.Seq)
	}

	// Replaying from TailCursor must yield zero historical events.
	var replayed []*LifecycleEvent
	nextCursor, err := wal.ReplayFromCursor(cursor, func(ev *LifecycleEvent) error {
		replayed = append(replayed, ev)
		return nil
	})
	if err != nil {
		t.Fatalf("ReplayFromCursor at tail: %v", err)
	}
	if len(replayed) != 0 {
		t.Fatalf("expected 0 historical events, got %d", len(replayed))
	}

	// Append 2 live events and verify only those 2 are delivered.
	for _, id := range []string{"BLI-live-1", "BLI-live-2"} {
		if err := wal.Append(&LifecycleEvent{
			ID:        id,
			Kind:      "backlog_item",
			EventType: EventTypeReferenceLinked,
			Ts:        time.Now(),
		}); err != nil {
			t.Fatalf("Append live %s: %v", id, err)
		}
	}
	if err := wal.Sync(); err != nil {
		t.Fatalf("Sync live: %v", err)
	}

	_, err = wal.ReplayFromCursor(nextCursor, func(ev *LifecycleEvent) error {
		replayed = append(replayed, ev)
		return nil
	})
	if err != nil {
		t.Fatalf("ReplayFromCursor live: %v", err)
	}
	if len(replayed) != 2 {
		t.Fatalf("expected 2 live events, got %d", len(replayed))
	}
	if replayed[0].ID != "BLI-live-1" || replayed[1].ID != "BLI-live-2" {
		t.Fatalf("unexpected live event IDs: %s, %s", replayed[0].ID, replayed[1].ID)
	}
}

func TestLifecycleEventWAL_TailCursor_EmptyWAL(t *testing.T) {
	dir := t.TempDir()
	wal, err := NewLifecycleEventWAL(dir)
	if err != nil {
		t.Fatalf("NewLifecycleEventWAL: %v", err)
	}
	defer func() {
		if closeErr := wal.Close(); closeErr != nil {
			t.Logf("wal close: %v", closeErr)
		}
	}()

	cursor := wal.TailCursor()
	if cursor.Offset != 0 || cursor.Seq != 0 {
		t.Fatalf("expected zero cursor on empty WAL, got %+v", cursor)
	}

	if err := wal.Append(&LifecycleEvent{
		ID:        "BLI-first",
		Kind:      "backlog_item",
		EventType: EventTypeReferenceLinked,
		Ts:        time.Now(),
	}); err != nil {
		t.Fatalf("Append: %v", err)
	}
	if err := wal.Sync(); err != nil {
		t.Fatalf("Sync: %v", err)
	}

	var got []*LifecycleEvent
	if _, err := wal.ReplayFromCursor(cursor, func(ev *LifecycleEvent) error {
		got = append(got, ev)
		return nil
	}); err != nil {
		t.Fatalf("ReplayFromCursor: %v", err)
	}
	if len(got) != 1 || got[0].ID != "BLI-first" {
		t.Fatalf("expected [BLI-first], got %+v", got)
	}
}
