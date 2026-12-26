package goroutinelabels

import (
	"context"
	"errors"
	"io"
	"os"
	"runtime/pprof"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

func TestCoverageElevation_WithLabelVariants(t *testing.T) {
	t.Parallel()

	// Nil context defaults to context.Background and attaches name label.
	ctxNil := WithLabel(nil, "nil_ctx_worker") //nolint:staticcheck // intentionally testing nil context guard
	if val, ok := pprof.Label(ctxNil, labelKeyName); !ok || val != "nil_ctx_worker" {
		t.Fatalf("expected name label nil_ctx_worker, got %q (ok=%v)", val, ok)
	}

	// First string sets purpose; additional strings are ignored.
	ctxPurpose := WithLabel(context.Background(), "purpose_worker", "primary_purpose", "ignored_purpose")
	if val, ok := pprof.Label(ctxPurpose, labelKeyPurpose); !ok || val != "primary_purpose" {
		t.Fatalf("expected purpose primary_purpose, got %q (ok=%v)", val, ok)
	}

	// Plain func() callback executes under pprof.Do.
	var fnRan bool
	WithLabel(context.Background(), "fn_worker", "exec_fn", func() {
		fnRan = true
	})
	if !fnRan {
		t.Fatal("expected func() callback in WithLabel to execute")
	}

	// Context callback executes under pprof.Do with labeled context.
	var gotName string
	var gotOK bool
	WithLabel(context.Background(), "ctx_fn_worker", "exec_ctx_fn", func(c context.Context) {
		gotName, gotOK = pprof.Label(c, labelKeyName)
	})
	if !gotOK || gotName != "ctx_fn_worker" {
		t.Fatalf("expected labeled ctx name ctx_fn_worker, got %q (ok=%v)", gotName, gotOK)
	}
}

func TestCoverageElevation_BudgetUnboundedAvailableAndReleaseClamp(t *testing.T) {
	t.Parallel()

	unbounded := NewBudget(BudgetConfig{MaxTotal: 0})
	if avail := unbounded.Available(); avail != 1<<30 {
		t.Fatalf("unbounded Available() = %d, want %d", avail, 1<<30)
	}

	bounded := NewBudget(BudgetConfig{MaxTotal: 4})
	release, err := bounded.Reserve(2)
	if err != nil {
		t.Fatalf("Reserve(2) unexpected error: %v", err)
	}
	// Force reserved below the release decrement to exercise the floor clamp.
	bounded.reserved.Store(0)
	release()
	if got := bounded.Reserved(); got != 0 {
		t.Fatalf("Reserved() after clamped release = %d, want 0", got)
	}
}

func TestCoverageElevation_HandlePanicStderrFallbackAndWriteError(t *testing.T) {
	SetDefaultPanicHandler(nil)
	origStderr := os.Stderr
	t.Cleanup(func() {
		os.Stderr = origStderr
		SetDefaultPanicHandler(nil)
	})

	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	defer func() {
		if closeErr := r.Close(); closeErr != nil {
			t.Errorf("close read end: %v", closeErr)
		}
	}()

	before := GetUnhandledPanicsTotal()
	os.Stderr = w
	handlePanic("stderr_worker", "stderr_fallback", nil, "boom_stderr")
	if err := w.Close(); err != nil {
		t.Fatalf("close write end: %v", err)
	}

	out, err := io.ReadAll(r)
	if err != nil {
		t.Fatalf("read stderr pipe: %v", err)
	}
	if !strings.Contains(string(out), "stderr_worker") || !strings.Contains(string(out), "boom_stderr") {
		t.Fatalf("expected panic output on stderr, got %q", string(out))
	}

	// Writing to an already-closed stderr must return cleanly without panicking.
	handlePanic("closed_stderr_worker", "stderr_write_error", nil, "boom_closed")
	if got := GetUnhandledPanicsTotal(); got != before+2 {
		t.Fatalf("unhandled panics = %d, want %d", got, before+2)
	}
}

func TestCoverageElevation_StartWithResultCleanup(t *testing.T) {
	t.Parallel()

	var cleaned atomic.Bool
	var wg sync.WaitGroup
	resCh := make(chan any, 1)

	run := NewGoroutine("result_cleanup_worker", "verify cleanup on StartWithResult").
		WithWaitGroup(&wg).
		WithCleanup(func() { cleaned.Store(true) }).
		StartWithResult(resCh)

	run(func() (any, error) {
		return "ok_payload", nil
	})
	wg.Wait()

	if !cleaned.Load() {
		t.Fatal("expected cleanupFunc to execute for StartWithResult")
	}
	if got := <-resCh; got != "ok_payload" {
		t.Fatalf("result = %v, want ok_payload", got)
	}
}

func TestCoverageElevation_PoolBoundariesAndErrorPaths(t *testing.T) {
	t.Parallel()

	// Nil pool IsStopped and nil-channel QueuePressureSnapshot.
	var nilPool *Pool
	if !nilPool.IsStopped() {
		t.Fatal("expected nil pool IsStopped() == true")
	}
	rawPool := &Pool{size: 3}
	if w, q, c := rawPool.QueuePressureSnapshot(); w != 3 || q != 0 || c != 0 {
		t.Fatalf("rawPool snapshot = (%d,%d,%d), want (3,0,0)", w, q, c)
	}

	// Negative queueSize clamps to 0.
	b := NewBudget(BudgetConfig{MaxTotal: 4})
	p := b.NewPool("neg_queue_pool", "negative queue clamp", 1, -3)
	if p.IsStopped() {
		t.Fatal("expected newly created pool IsStopped() == false")
	}
	if w, q, c := p.QueuePressureSnapshot(); w != 1 || q != 0 || c != 0 {
		t.Fatalf("clamped queue snapshot = (%d,%d,%d), want (1,0,0)", w, q, c)
	}

	p.Start(context.Background())

	// Nil context normalization + task error accounting.
	beforeErrs := poolTaskErrorsTotal.Load()
	doneErr := make(chan struct{})
	if err := p.Submit(nil, func(ctx context.Context) error { //nolint:staticcheck // testing nil ctx normalization
		defer close(doneErr)
		return errors.New("intentional worker error")
	}); err != nil {
		t.Fatalf("Submit(nil, errFn) failed: %v", err)
	}
	<-doneErr
	p.Stop()

	if !p.IsStopped() {
		t.Fatal("expected stopped pool IsStopped() == true")
	}
	if poolTaskErrorsTotal.Load() <= beforeErrs {
		t.Fatal("expected poolTaskErrorsTotal to increment on task error")
	}
}

func TestCoverageElevation_PoolDrainAndSubmitNonBlockingCanceled(t *testing.T) {
	t.Parallel()

	b := NewBudget(BudgetConfig{MaxTotal: 6})

	// 1. SubmitNonBlocking observes runCtx.Done() when worker is busy and runCtx is cancelled.
	pCancel := b.NewPool("nb_cancel_pool", "non-blocking runCtx cancel", 1, 0)
	runCtx, cancelRun := context.WithCancel(context.Background())
	pCancel.Start(runCtx)

	busy := make(chan struct{})
	release := make(chan struct{})
	if err := pCancel.Submit(context.Background(), func(context.Context) error {
		close(busy)
		<-release
		return nil
	}); err != nil {
		t.Fatalf("initial Submit failed: %v", err)
	}
	<-busy
	cancelRun()

	sawCanceled := false
	for range 64 {
		err := pCancel.SubmitNonBlocking(nil, func(context.Context) error { return nil }) //nolint:staticcheck // testing nil ctx guard
		if errors.Is(err, context.Canceled) {
			sawCanceled = true
			break
		}
	}
	close(release)
	pCancel.Stop()
	if !sawCanceled {
		t.Fatal("expected SubmitNonBlocking to observe runCtx cancellation")
	}

	// 2. Worker drains remaining buffered work after runCtx cancellation.
	for range 4 {
		pDrain := b.NewPool("drain_pool", "drain buffered work on cancel", 1, 4)
		drainCtx, cancelDrain := context.WithCancel(context.Background())
		pDrain.Start(drainCtx)

		wBusy := make(chan struct{})
		wRelease := make(chan struct{})
		if err := pDrain.Submit(context.Background(), func(context.Context) error {
			close(wBusy)
			<-wRelease
			return nil
		}); err != nil {
			t.Fatalf("drain initial submit: %v", err)
		}
		<-wBusy

		var drained atomic.Int32
		for range 3 {
			if err := pDrain.SubmitNonBlocking(context.Background(), func(context.Context) error {
				drained.Add(1)
				return nil
			}); err != nil {
				t.Fatalf("drain buffered submit: %v", err)
			}
		}
		cancelDrain()
		close(wRelease)
		pDrain.Stop()
		if got := drained.Load(); got != 3 {
			t.Fatalf("expected 3 drained buffered tasks, got %d", got)
		}
	}
}
