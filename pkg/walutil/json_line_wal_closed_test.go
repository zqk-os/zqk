package walutil

import (
	"errors"
	"testing"
	"time"
)

type testWALEvent struct {
	Seq  int64     `json:"seq"`
	Body string    `json:"body"`
	TS   time.Time `json:"ts"`
}

func TestJSONLineWAL_AppendAndSyncAfterCloseFailClosedNoPanic(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	w, err := OpenJSONLineWAL[testWALEvent](root, "closed_guard.wal", ".ck", 1024)
	if err != nil {
		t.Fatalf("OpenJSONLineWAL: %v", err)
	}

	// Oversized line must fail without advancing nextSeq
	err = w.Append(func(seq int64, ts time.Time) testWALEvent {
		return testWALEvent{Seq: seq, Body: "0123456789abcdef0123456789abcdef", TS: ts}
	}, 16)
	if err == nil {
		t.Fatalf("expected oversized line error")
	}

	var gotSeq int64
	if err := w.Append(func(seq int64, ts time.Time) testWALEvent {
		gotSeq = seq
		return testWALEvent{Seq: seq, Body: "ok", TS: ts}
	}, 1024); err != nil {
		t.Fatalf("Append valid event: %v", err)
	}
	if gotSeq != 1 {
		t.Fatalf("expected nextSeq to remain 1 after rejected append, got %d", gotSeq)
	}

	if err := w.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	// Calling Sync or Append after Close must return ErrWALClosed instead of panicking
	if err := w.Sync(); !errors.Is(err, ErrWALClosed) {
		t.Fatalf("Sync after Close = %v, want ErrWALClosed", err)
	}
	if err := w.Append(func(seq int64, ts time.Time) testWALEvent {
		return testWALEvent{Seq: seq, Body: "late", TS: ts}
	}, 1024); !errors.Is(err, ErrWALClosed) {
		t.Fatalf("Append after Close = %v, want ErrWALClosed", err)
	}
}
