package dispatch

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
)

type dispatchExitCodeErr struct {
	code int
	msg  string
}

func (e dispatchExitCodeErr) Error() string { return e.msg }
func (e dispatchExitCodeErr) ExitCode() int { return e.code }

func TestInstanceContext_StorageAndNilSetRegistry(t *testing.T) {
	var nilIC *InstanceContext
	nilIC.SetRegistry(KeySpecLoader, "ignored")

	ic := &InstanceContext{
		ProjectRoot: t.TempDir(),
		Profile:     "mcp",
	}
	if got := ic.GetStorage(); got != nil {
		t.Fatalf("expected nil storage on initialized InstanceContext, got %v", got)
	}
}

func TestStartGlobalPool_IdempotentAndRunViaPoolBoundaries(t *testing.T) {
	StopGlobalPool()
	StartGlobalPool(context.Background())
	// Calling StartGlobalPool twice must be an idempotent no-op.
	StartGlobalPool(context.Background())
	t.Cleanup(StopGlobalPool)

	if err := RunViaPool(context.Background(), nil, func(context.Context) error { return nil }); err == nil {
		t.Fatal("expected error for nil work item in RunViaPool")
	}

	called := false
	item := &WorkItem{
		OperationType: "nil_ctx_pool_op",
		ProjectRoot:   t.TempDir(),
	}
	//nolint:staticcheck // intentionally verifying nil context fallback guard
	if err := RunViaPool(nil, item, func(context.Context) error {
		called = true
		return nil
	}); err != nil {
		t.Fatalf("RunViaPool(nil ctx) returned error: %v", err)
	}
	if !called || item.OperationID == emptyValue {
		t.Fatalf("expected runner executed with auto OperationID, called=%v id=%q", called, item.OperationID)
	}

	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	err := RunViaPool(canceledCtx, &WorkItem{
		OperationType: "pre_canceled_pool_op",
		ProjectRoot:   t.TempDir(),
	}, func(context.Context) error {
		t.Error("runner must not execute when execCtx is already canceled")
		return nil
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled from pool.Submit, got %v", err)
	}
}

func TestRunViaPool_DeterministicPoolSaturationDeadline(t *testing.T) {
	StopGlobalPool()
	StartGlobalPool(context.Background())
	t.Cleanup(StopGlobalPool)

	workerStarted := make(chan struct{}, DefaultPoolWorkerCount)
	release := make(chan struct{})
	var releaseOnce sync.Once
	unlockAll := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(unlockAll)

	globalPoolMu.Lock()
	pool := globalPool
	globalPoolMu.Unlock()
	if pool == nil {
		t.Fatal("expected globalPool to be active")
	}

	// Pin all worker goroutines deterministically.
	for range DefaultPoolWorkerCount {
		if err := pool.Submit(context.Background(), func(context.Context) error {
			workerStarted <- struct{}{}
			<-release
			return nil
		}); err != nil {
			t.Fatalf("failed to submit worker blocker: %v", err)
		}
	}
	for range DefaultPoolWorkerCount {
		select {
		case <-workerStarted:
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for all dispatch pool workers to engage")
		}
	}

	// Deterministically fill every remaining queue slot until ErrPoolFull.
	filled := 0
	for {
		err := pool.SubmitNonBlocking(context.Background(), func(context.Context) error {
			<-release
			return nil
		})
		if errors.Is(err, goroutinelabels.ErrPoolFull) {
			break
		}
		if err != nil {
			t.Fatalf("unexpected error while saturating pool queue: %v", err)
		}
		filled++
		if filled > DefaultPoolQueueSize*2 {
			t.Fatalf("queue saturation did not reach ErrPoolFull after %d items", filled)
		}
	}

	satCtx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	err := RunViaPool(satCtx, &WorkItem{
		OperationType: "saturated_pool_submit",
		ProjectRoot:   t.TempDir(),
	}, func(context.Context) error {
		return nil
	})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected context.DeadlineExceeded on saturated pool, got %v", err)
	}

	unlockAll()
	StopGlobalPool()
}

func TestRunWithProgress_NilCtxExitCode3AndDefaultHeartbeatInterval(t *testing.T) {
	item := &WorkItem{
		OperationID:   "nil_ctx_progress_1",
		OperationType: "nil_ctx_progress",
		ProjectRoot:   t.TempDir(),
	}
	//nolint:staticcheck // intentionally verifying nil context fallback guard
	if err := runWithProgress(nil, item, func(context.Context) error {
		return nil
	}); err != nil {
		t.Fatalf("runWithProgress(nil) returned error: %v", err)
	}
	if item.Profile == emptyValue {
		t.Fatal("expected runWithProgress to default empty Profile")
	}

	warnErr := dispatchExitCodeErr{code: 3, msg: "completed with warnings"}
	gotWarn := Run(context.Background(), &WorkItem{
		OperationType: "exit_code_3_op",
		ProjectRoot:   t.TempDir(),
	}, func(context.Context) error {
		return warnErr
	})
	if !errors.Is(gotWarn, warnErr) {
		t.Fatalf("expected exit code 3 error, got %v", gotWarn)
	}

	failErr := dispatchExitCodeErr{code: 1, msg: "hard failure"}
	gotFail := Run(context.Background(), &WorkItem{
		OperationType: "exit_code_1_op",
		ProjectRoot:   t.TempDir(),
	}, func(context.Context) error {
		return failErr
	})
	if !errors.Is(gotFail, failErr) {
		t.Fatalf("expected exit code 1 error, got %v", gotFail)
	}

	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	runProgressHeartbeat(canceledCtx, nil, "default_interval_op", &progressState{}, 0)
}
