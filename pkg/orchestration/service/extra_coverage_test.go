package service

import (
	"context"
	"errors"
	"fmt"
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

func newTestWAL(t *testing.T) (*lifecycle.LifecycleEventWAL, string) {
	t.Helper()
	root := t.TempDir()
	wal, err := lifecycle.NewLifecycleEventWAL(root)
	if err != nil {
		t.Fatalf("NewLifecycleEventWAL: %v", err)
	}
	t.Cleanup(func() {
		if closeErr := wal.Close(); closeErr != nil {
			t.Errorf("wal.Close: %v", closeErr)
		}
	})
	return wal, root
}

func seedWALEvents(t *testing.T, wal *lifecycle.LifecycleEventWAL, events ...*lifecycle.LifecycleEvent) {
	t.Helper()
	for _, ev := range events {
		if err := wal.Append(ev); err != nil {
			t.Fatalf("wal.Append(%s): %v", ev.ID, err)
		}
	}
	if err := wal.Sync(); err != nil {
		t.Fatalf("wal.Sync: %v", err)
	}
}

func startServiceRun(errCh chan<- error, svc *SynthesisService, ctx context.Context, purpose string) {
	goroutinelabels.NewGoroutine("test.synthesis_service", purpose).StartSimple(func() {
		errCh <- svc.Run(ctx)
	})
}

func awaitServiceStop(t *testing.T, errCh <-chan error, timeout time.Duration, expected ...error) {
	t.Helper()
	select {
	case err := <-errCh:
		for _, want := range expected {
			if errors.Is(err, want) {
				return
			}
		}
		t.Fatalf("Run returned %v, want one of %v", err, expected)
	case <-time.After(timeout):
		t.Fatal("timeout waiting for SynthesisService.Run to stop")
	}
}

func startCancelableService(t *testing.T, svc *SynthesisService, purpose string) (context.CancelFunc, <-chan error) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	errCh := make(chan error, 1)
	startServiceRun(errCh, svc, ctx, purpose)
	return cancel, errCh
}

func runServiceUntilTimeout(t *testing.T, svc *SynthesisService, runDuration time.Duration, purpose string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), runDuration)
	defer cancel()
	errCh := make(chan error, 1)
	startServiceRun(errCh, svc, ctx, purpose)
	awaitServiceStop(t, errCh, 3*time.Second, context.Canceled, context.DeadlineExceeded)
}

func TestSynthesisIntentWorkersCapsAtEight(t *testing.T) {
	// Intentionally serial: mutates process-wide GOMAXPROCS, which must not race
	// with parallel tests that size worker pools via synthesisIntentWorkers().
	prev := runtime.GOMAXPROCS(16)
	defer runtime.GOMAXPROCS(prev)
	if got := synthesisIntentWorkers(); got != 8 {
		t.Fatalf("synthesisIntentWorkers()=%d want 8 with GOMAXPROCS=16", got)
	}
}

func TestSynthesisService_NonIntentAndErrorPaths(t *testing.T) {
	t.Parallel()
	wal, _ := newTestWAL(t)
	tck := ticker.NewActivityTicker()
	orch := &errOrchestrator{called: make(chan struct{}, 1)}
	svc := NewSynthesisService(wal, orch, tck)

	seedWALEvents(t, wal,
		&lifecycle.LifecycleEvent{
			EventType: "unrelated_noise",
			ID:        "NOISE-1",
		},
		&lifecycle.LifecycleEvent{
			EventType: orchestration.LogKeyIntentSubmission,
			ID:        "INTENT-ERR-1",
			Scope:     map[string]string{"k": "test-scope"},
		},
	)

	cancel, errCh := startCancelableService(t, svc, "non-intent-error-paths")

	select {
	case <-orch.called:
	case <-time.After(3 * time.Second):
		t.Fatal("timeout waiting for error intent to be processed")
	}
	cancel()

	awaitServiceStop(t, errCh, 3*time.Second, context.Canceled)
}

func TestSynthesisService_IdleBackoffThenCancel(t *testing.T) {
	t.Parallel()
	wal, _ := newTestWAL(t)
	svc := NewSynthesisService(wal, &mockOrchestrator{}, nil)
	runServiceUntilTimeout(t, svc, 80*time.Millisecond, "idle-backoff-cancel")
}

func TestSynthesisService_CancelWhileIntentQueued(t *testing.T) {
	t.Parallel()
	wal, _ := newTestWAL(t)

	// Seed enough intents before starting Run so replay saturates workers and
	// the bounded intent channel deterministically on the first tick.
	events := make([]*lifecycle.LifecycleEvent, 64)
	for i := range events {
		events[i] = &lifecycle.LifecycleEvent{
			EventType: orchestration.LogKeyIntentSubmission,
			ID:        fmt.Sprintf("INTENT-BLOCK-%02d", i),
		}
	}
	seedWALEvents(t, wal, events...)

	workers := synthesisIntentWorkers()
	blocker := &blockingOrchestrator{started: make(chan struct{}, workers)}
	svc := NewSynthesisService(wal, blocker, nil)

	cancel, errCh := startCancelableService(t, svc, "cancel-while-queued")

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

	awaitServiceStop(t, errCh, 3*time.Second, context.Canceled)
}

func TestSynthesisService_ReplayErrorPath(t *testing.T) {
	t.Parallel()
	wal, root := newTestWAL(t)
	svc := NewSynthesisService(wal, &mockOrchestrator{}, nil)

	// Corrupt the WAL file before starting Run so ReplayFromCursor fails on the first tick.
	walPath := filepath.Join(root, paths.ProjectDataDir, paths.WalDir, "lifecycle_events.wal")
	if err := fileutil.WriteFile(walPath, []byte("{not-json\n"), paths.FilePerm600); err != nil {
		t.Fatalf("corrupt wal: %v", err)
	}

	runServiceUntilTimeout(t, svc, 120*time.Millisecond, "replay-error-path")
}
