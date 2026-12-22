// BLI-1797207355113662000-79a83850 coverage elevation past 90%.
package service

import (
	"context"
	"errors"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/lifecycle"
	"github.com/zqk-os/zqk/pkg/orchestration"
	"github.com/zqk-os/zqk/pkg/orchestration/ticker"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type errOrchestrator struct {
	called chan struct{}
}

func (m *errOrchestrator) ProcessIntent(ctx context.Context, intent orchestration.RawIntent) (orchestration.CapabilityRef, error) {
	if m.called != nil {
		select {
		case m.called <- struct{}{}:
		default:
		}
	}
	return orchestration.CapabilityRef{}, errors.New("process intent failed")
}

type blockingOrchestrator struct {
	started chan struct{}
}

func (m *blockingOrchestrator) ProcessIntent(ctx context.Context, intent orchestration.RawIntent) (orchestration.CapabilityRef, error) {
	select {
	case m.started <- struct{}{}:
	default:
	}
	<-ctx.Done()
	return orchestration.CapabilityRef{}, ctx.Err()
}

func startServiceRun(errCh chan<- error, svc *SynthesisService, ctx context.Context, purpose string) {
	goroutinelabels.NewGoroutine("test.synthesis_service", purpose).StartSimple(func() {
		errCh <- svc.Run(ctx)
	})
}

func TestSynthesisIntentWorkersCapsAtEight(t *testing.T) {
	t.Parallel()
	prev := runtime.GOMAXPROCS(16)
	t.Cleanup(func() { runtime.GOMAXPROCS(prev) })
	if got := synthesisIntentWorkers(); got != 8 {
		t.Fatalf("synthesisIntentWorkers()=%d want 8 with GOMAXPROCS=16", got)
	}
}

func TestSynthesisService_NonIntentAndErrorPaths(t *testing.T) {
	t.Parallel()
	wal, err := lifecycle.NewLifecycleEventWAL(t.TempDir())
	if err != nil {
		t.Fatalf("wal: %v", err)
	}
	tck := ticker.NewActivityTicker()
	orch := &errOrchestrator{called: make(chan struct{}, 1)}
	svc := NewSynthesisService(wal, orch, tck)

	if err := wal.Append(&lifecycle.LifecycleEvent{
		EventType: "unrelated_noise",
		ID:        "NOISE-1",
	}); err != nil {
		t.Fatalf("append noise: %v", err)
	}
	if err := wal.Append(&lifecycle.LifecycleEvent{
		EventType: orchestration.LogKeyIntentSubmission,
		ID:        "INTENT-ERR-1",
		Scope:     map[string]string{"k": "test-scope"},
	}); err != nil {
		t.Fatalf("append intent: %v", err)
	}
	if err := wal.Sync(); err != nil {
		t.Fatalf("sync: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	errCh := make(chan error, 1)
	startServiceRun(errCh, svc, ctx, "non-intent-error-paths")

	select {
	case <-orch.called:
	case <-time.After(3 * time.Second):
		t.Fatal("timeout waiting for error intent to be processed")
	}
	cancel()

	select {
	case err := <-errCh:
		if err != nil && !errors.Is(err, context.Canceled) {
			t.Fatalf("Run: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timeout waiting for Run cancel")
	}
}

func TestSynthesisService_IdleBackoffThenCancel(t *testing.T) {
	t.Parallel()
	wal, err := lifecycle.NewLifecycleEventWAL(t.TempDir())
	if err != nil {
		t.Fatalf("wal: %v", err)
	}
	svc := NewSynthesisService(wal, &mockOrchestrator{}, nil)

	ctx, cancel := context.WithTimeout(context.Background(), 80*time.Millisecond)
	defer cancel()
	errCh := make(chan error, 1)
	startServiceRun(errCh, svc, ctx, "idle-backoff-cancel")

	select {
	case err := <-errCh:
		if err != nil && !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("Run: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timeout waiting for Run cancel")
	}
}

func TestSynthesisService_CancelWhileIntentQueued(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	wal, err := lifecycle.NewLifecycleEventWAL(root)
	if err != nil {
		t.Fatalf("wal: %v", err)
	}
	workers := synthesisIntentWorkers()
	blocker := &blockingOrchestrator{started: make(chan struct{}, workers)}
	svc := NewSynthesisService(wal, blocker, nil)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	errCh := make(chan error, 1)
	startServiceRun(errCh, svc, ctx, "cancel-while-queued")

	// Seed enough intents to fill the worker channel once workers block.
	for i := 0; i < 64; i++ {
		if err := wal.Append(&lifecycle.LifecycleEvent{
			EventType: orchestration.LogKeyIntentSubmission,
			ID:        "INTENT-BLOCK-" + string(rune('A'+i%26)) + string(rune('0'+i/26)),
		}); err != nil {
			t.Fatalf("append: %v", err)
		}
	}
	_ = wal.Sync()

	for i := 0; i < workers; i++ {
		select {
		case <-blocker.started:
		case <-time.After(2 * time.Second):
			t.Fatalf("worker %d never started ProcessIntent", i)
		}
	}

	// Wait deterministically for the intent channel to saturate, then cancel to hit ctx.Done branch.
	deadline := time.NewTimer(2 * time.Second)
	defer deadline.Stop()
	poll := time.NewTicker(5 * time.Millisecond)
	defer poll.Stop()
	for svc.intentCh == nil || len(svc.intentCh) < cap(svc.intentCh) {
		select {
		case <-deadline.C:
			t.Fatal("intent channel did not saturate before timeout")
		case <-poll.C:
		}
	}
	cancel()

	select {
	case err := <-errCh:
		if err != nil && !errors.Is(err, context.Canceled) {
			t.Fatalf("Run: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timeout waiting for Run cancel")
	}
}

func TestSynthesisService_ReplayErrorPath(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	wal, err := lifecycle.NewLifecycleEventWAL(root)
	if err != nil {
		t.Fatalf("wal: %v", err)
	}
	svc := NewSynthesisService(wal, &mockOrchestrator{}, nil)

	// Corrupt the WAL file BEFORE starting Run so ReplayFromCursor fails immediately on first tick.
	walPath := filepath.Join(root, paths.ProjectDataDir, paths.WalDir, "lifecycle_events.wal")
	if err := fileutil.WriteFile(walPath, []byte("{not-json\n"), paths.FilePerm600); err != nil {
		dir := filepath.Join(root, paths.ProjectDataDir, paths.WalDir)
		entries, _ := fileutil.ReadDir(dir)
		for _, e := range entries {
			_ = fileutil.RemoveAll(filepath.Join(dir, e.Name()))
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Millisecond)
	defer cancel()
	errCh := make(chan error, 1)
	startServiceRun(errCh, svc, ctx, "replay-error-path")

	select {
	case err := <-errCh:
		if err != nil && !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("Run: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timeout waiting for Run cancel")
	}
}
