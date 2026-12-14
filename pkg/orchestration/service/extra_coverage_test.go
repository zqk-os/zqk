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

type errOrchestrator struct{}

func (m *errOrchestrator) ProcessIntent(ctx context.Context, intent orchestration.RawIntent) (orchestration.CapabilityRef, error) {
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
	svc := NewSynthesisService(wal, &errOrchestrator{}, tck)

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

	time.Sleep(200 * time.Millisecond)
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

	ctx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	startServiceRun(errCh, svc, ctx, "idle-backoff-cancel")

	time.Sleep(80 * time.Millisecond)
	cancel()

	select {
	case err := <-errCh:
		if err != nil && !errors.Is(err, context.Canceled) {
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
	blocker := &blockingOrchestrator{started: make(chan struct{}, 8)}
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

	select {
	case <-blocker.started:
	case <-time.After(2 * time.Second):
		t.Fatal("workers never started ProcessIntent")
	}

	// Allow replay loop to attempt a blocked send, then cancel to hit ctx.Done branch.
	time.Sleep(150 * time.Millisecond)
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

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	errCh := make(chan error, 1)
	startServiceRun(errCh, svc, ctx, "replay-error-path")

	// Corrupt the WAL file so ReplayFromCursor fails and hits the error log branch.
	walPath := filepath.Join(root, paths.ProjectDataDir, paths.WalDir, "lifecycle_events.wal")
	if err := fileutil.WriteFile(walPath, []byte("{not-json\n"), paths.FilePerm600); err != nil {
		dir := filepath.Join(root, paths.ProjectDataDir, paths.WalDir)
		entries, _ := fileutil.ReadDir(dir)
		for _, e := range entries {
			_ = fileutil.RemoveAll(filepath.Join(dir, e.Name()))
		}
	}

	time.Sleep(120 * time.Millisecond)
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
