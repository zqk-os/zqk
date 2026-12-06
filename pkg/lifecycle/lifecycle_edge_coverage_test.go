package lifecycle

import (
	"path/filepath"
	"testing"

	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestLifecycleEdgeCoverage_WakerAndEventWAL(t *testing.T) {
	t.Parallel()

	// JobWakerRegistry: HasSubscribers, Subscribe/Unsubscribe, wildcard, Dispatch edge cases, double Close.
	reg := NewJobWakerRegistry()
	if reg.HasSubscribers("job-1") {
		t.Fatalf("expected HasSubscribers=false on fresh registry")
	}
	ch, unsub := reg.Register("job-1")
	if ch == nil || !reg.HasSubscribers("job-1") || reg.HasSubscribers("job-2") {
		t.Fatalf("unexpected HasSubscribers after Register")
	}
	unsub()
	if reg.HasSubscribers("job-1") {
		t.Fatalf("expected HasSubscribers=false after Unregister")
	}

	wch, wunsub := reg.RegisterWildcard()
	if wch == nil || !reg.HasSubscribers("any-job") {
		t.Fatalf("expected HasSubscribers=true with wildcard subscriber")
	}
	if got := reg.Dispatch(nil); got != 0 {
		t.Fatalf("expected 0 dispatched for nil event, got %d", got)
	}
	if got := reg.Dispatch(&LifecycleEvent{EventType: "unknown_event_type", ID: "job-1"}); got != 0 {
		t.Fatalf("expected 0 dispatched for unknown event type, got %d", got)
	}
	wunsub()
	reg.Close()
	reg.Close() // idempotent second Close
	if got := reg.Dispatch(&LifecycleEvent{EventType: EventTypeStatusTransition, ID: "job-1"}); got != 0 {
		t.Fatalf("expected 0 dispatched after Close, got %d", got)
	}

	// NewLifecycleEventWAL: empty root and blocked .zqk regular file.
	if _, err := NewLifecycleEventWAL(""); err == nil {
		t.Fatalf("expected error for empty projectRoot")
	}
	blocker := filepath.Join(t.TempDir(), "blocker")
	_ = fileutil.WriteStandardFile(blocker, []byte("x"))
	if _, err := NewLifecycleEventWAL(blocker); err == nil {
		t.Fatalf("expected error when projectRoot is a regular file")
	}

	// Append(nil) is a clean no-op.
	wal, err := NewLifecycleEventWAL(t.TempDir())
	if err != nil {
		t.Fatalf("NewLifecycleEventWAL: %v", err)
	}
	defer func() { _ = wal.Close() }()
	if err := wal.Append(nil); err != nil {
		t.Fatalf("expected nil error for Append(nil), got %v", err)
	}
}
