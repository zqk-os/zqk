package indexer

import (
	"context"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/lifecycle"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/testkit"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// TestCoverageElevation_EmbeddingAndWorkerContextGuards exercises nil-context
// normalization and pre-cancelled context fail-closed paths on LLMEmbeddingService
// and IndexerWorker.
func TestCoverageElevation_EmbeddingAndWorkerContextGuards(t *testing.T) {
	t.Parallel()

	var nilCtx context.Context

	svc := NewLLMEmbeddingService(extraLLM{})
	vec, err := svc.Embed(nilCtx, "boundary-payload")
	if err != nil {
		t.Fatalf("Embed(nilCtx) unexpected error: %v", err)
	}
	if len(vec) != 1 || vec[0] != float32(len("boundary-payload")) {
		t.Fatalf("Embed(nilCtx) unexpected vector: %v", vec)
	}

	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := svc.Embed(canceledCtx, "cancelled"); err == nil {
		t.Fatal("Embed(canceledCtx) expected context cancellation error")
	}

	store := &stubMemoryStore{}
	worker := NewIndexerWorker(stubEmbedder{}, store)
	if err := worker.Index(nilCtx, "  REQ-NIL-CTX  ", "content"); err != nil {
		t.Fatalf("Index(nilCtx) unexpected error: %v", err)
	}
	if store.upsertedID != "REQ-NIL-CTX" {
		t.Fatalf("Index(nilCtx) expected trimmed ID REQ-NIL-CTX, got %q", store.upsertedID)
	}
}

// TestCoverageElevation_ListenerIdlePollAndReplayError exercises the idle poll
// backoff branch (delivered == 0) and WAL replay error logging branch in
// IndexerListener.Run without relying on permissions or time.Sleep.
func TestCoverageElevation_ListenerIdlePollAndReplayError(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	wal, err := lifecycle.NewLifecycleEventWAL(tmpDir)
	if err != nil {
		t.Fatalf("NewLifecycleEventWAL: %v", err)
	}
	walPath := wal.Path()
	if err := wal.Close(); err != nil {
		t.Fatalf("wal.Close: %v", err)
	}

	// Replace the WAL file with a directory so ReplayFromCursor fails cross-OS
	// (EISDIR on macOS and Linux, root-safe) and delivered remains 0, exercising
	// both the replay error log branch and the idle poll backoff branch.
	if err := fileutil.Remove(walPath); err != nil {
		t.Fatalf("remove wal file: %v", err)
	}
	if err := fileutil.Mkdir(walPath, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir wal path: %v", err)
	}

	listener := NewIndexerListener(wal, NewIndexerWorker(stubEmbedder{}, &stubMemoryStore{}))
	runCtx, cancel := context.WithTimeout(context.Background(), 2*lifecycle.WALIdlePollMin)
	defer cancel()

	done := make(chan error, 1)
	goroutinelabels.NewGoroutine("indexer_boundary_listener", "run indexer listener replay error test").StartSimple(func() {
		done <- listener.Run(runCtx)
	})

	select {
	case runErr := <-done:
		if runErr == nil {
			t.Fatal("expected context error when listener exits")
		}
	case <-time.After(3 * time.Second):
		cancel()
		t.Fatal("listener did not exit on context timeout")
	}

	// Verify clean idle poll on a normal empty WAL followed by live event arrival.
	emptyDir := t.TempDir()
	emptyWAL, err := lifecycle.NewLifecycleEventWAL(emptyDir)
	if err != nil {
		t.Fatalf("NewLifecycleEventWAL(empty): %v", err)
	}
	t.Cleanup(func() {
		if closeErr := emptyWAL.Close(); closeErr != nil {
			t.Errorf("close emptyWAL: %v", closeErr)
		}
	})

	store := &MockStore{}
	liveListener := NewIndexerListener(emptyWAL, NewIndexerWorker(stubEmbedder{}, store))
	liveCtx, liveCancel := context.WithCancel(context.Background())
	liveDone := make(chan error, 1)
	goroutinelabels.NewGoroutine("indexer_idle_then_live", "run indexer listener idle-to-live test").StartSimple(func() {
		liveDone <- liveListener.Run(liveCtx)
	})

	if err := emptyWAL.Append(&lifecycle.LifecycleEvent{
		EventType: lifecycle.EventTypeStatusTransition,
		Kind:      "requirement",
		ID:        "REQ-IDLE-LIVE-1",
	}); err != nil {
		liveCancel()
		t.Fatalf("emptyWAL.Append: %v", err)
	}
	if err := emptyWAL.Sync(); err != nil {
		liveCancel()
		t.Fatalf("emptyWAL.Sync: %v", err)
	}

	testkit.Eventually(t, 2*time.Second, 5*time.Millisecond, func() bool {
		return store.upsertCalled.Load()
	})
	liveCancel()
	select {
	case <-liveDone:
	case <-time.After(2 * time.Second):
		t.Fatal("live listener did not exit on cancel")
	}
}
