package dispatch

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
)

func TestRunAndRunViaPool_NilRunnerRejected(t *testing.T) {
	item := &WorkItem{
		OperationType: "nil_runner_test",
		ProjectRoot:   t.TempDir(),
	}
	if err := Run(context.Background(), item, nil); err == nil {
		t.Fatal("expected error for nil runner in Run")
	}
	if err := RunViaPool(context.Background(), item, nil); err == nil {
		t.Fatal("expected error for nil runner in RunViaPool")
	}
}

func TestRunViaPool_HonorsContextCancellationWithoutDeadlock(t *testing.T) {
	StopGlobalPool()
	StartGlobalPool(nil) //nolint:staticcheck // testing nil context guard
	t.Cleanup(StopGlobalPool)

	execCtx, cancel := context.WithCancel(context.Background())
	started := make(chan struct{})
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })

	item := &WorkItem{
		OperationType: "cancel_wait_test",
		ProjectRoot:   t.TempDir(),
	}

	done := make(chan error, 1)
	goroutinelabels.StartNamedGoroutine("dispatch-test", "run-via-pool-cancel", func() {
		done <- RunViaPool(execCtx, item, func(ctx context.Context) error {
			close(started)
			<-release
			return nil
		})
	})

	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for pool worker to start")
	}

	cancel()

	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("RunViaPool deadlocked instead of honoring execCtx cancellation")
	}
}
