package storagetesting

import (
	"context"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type tbExitSentinel struct {
	kind string
}

type tbPolicyRecorder struct {
	testing.TB
	skipped bool
	fataled bool
}

func (r *tbPolicyRecorder) Helper() {}

func (r *tbPolicyRecorder) Skip(args ...any) {
	r.skipped = true
	panic(tbExitSentinel{kind: "skip"})
}

func (r *tbPolicyRecorder) Fatal(args ...any) {
	r.fataled = true
	panic(tbExitSentinel{kind: "fatal"})
}

func (r *tbPolicyRecorder) Fatalf(format string, args ...any) {
	r.fataled = true
	panic(tbExitSentinel{kind: "fatalf"})
}

func runWithTBExit(fn func()) (caught string) {
	defer func() {
		if r := recover(); r != nil {
			if s, ok := r.(tbExitSentinel); ok {
				caught = s.kind
				return
			}
			panic(r)
		}
	}()
	fn()
	return ""
}

func TestModuleRootFromGoEnv_Success(t *testing.T) {
	got := ModuleRootFromGoEnv(t)
	req := RequireModuleRootFromGoEnv(t)
	if got == "" || got != req {
		t.Fatalf("expected matching non-empty module root, got %q and %q", got, req)
	}
	if _, err := fileutil.Stat(filepath.Join(got, "go.mod")); err != nil {
		t.Fatalf("expected go.mod in %q: %v", got, err)
	}
}

func TestModuleRootFromGoEnv_EmptyAndErrorPolicies(t *testing.T) {
	cases := []struct {
		name       string
		envKey     string
		envVal     string
		fn         func(testing.TB) string
		wantCaught string
		wantSkip   bool
		wantFatal  bool
	}{
		{"skip on empty GOMOD", "GO111MODULE", "off", ModuleRootFromGoEnv, "skip", true, false},
		{"fatal on empty GOMOD when required", "GO111MODULE", "off", RequireModuleRootFromGoEnv, "fatal", false, true},
		{"fatalf when go binary missing", "PATH", t.TempDir(), RequireModuleRootFromGoEnv, "fatalf", false, true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(tc.envKey, tc.envVal)
			rec := &tbPolicyRecorder{TB: t}
			caught := runWithTBExit(func() {
				if got := tc.fn(rec); got != "" {
					t.Errorf("unexpected root %q", got)
				}
			})
			if caught != tc.wantCaught || rec.skipped != tc.wantSkip || rec.fataled != tc.wantFatal {
				t.Fatalf("got caught=%q skipped=%v fataled=%v, want caught=%q skipped=%v fataled=%v",
					caught, rec.skipped, rec.fataled, tc.wantCaught, tc.wantSkip, tc.wantFatal)
			}
		})
	}
}

func TestWaitForConditionAndTimeout(t *testing.T) {
	t.Parallel()

	if WaitForCondition(t.Context(), nil, time.Millisecond) {
		t.Fatal("expected false for nil condition")
	}

	var nilCtx context.Context
	if !WaitForCondition(nilCtx, func() bool { return true }, 0) {
		t.Fatal("expected true for immediate condition with nil ctx and default poll")
	}

	var checks atomic.Int32
	if !WaitForCondition(t.Context(), func() bool {
		return checks.Add(1) >= 2
	}, time.Millisecond) {
		t.Fatal("expected condition to succeed on ticker poll")
	}

	cancelledCtx, cancel := context.WithCancel(t.Context())
	cancel()
	if WaitForCondition(cancelledCtx, func() bool { return false }, time.Hour) {
		t.Fatal("expected false when context is already cancelled")
	}

	if !WaitForConditionWithTimeout(nilCtx, func() bool { return true }, 50*time.Millisecond, time.Millisecond) {
		t.Fatal("expected true for WaitForConditionWithTimeout with nil ctx")
	}
	if WaitForConditionWithTimeout(t.Context(), func() bool { return false }, 5*time.Millisecond, time.Millisecond) {
		t.Fatal("expected false on timeout")
	}
}

func TestCallbackWaiter(t *testing.T) {
	t.Parallel()

	cw := NewCallbackWaiter()
	if cw.Count() != 0 || cw.HasWaiters() {
		t.Fatalf("unexpected initial state: count=%d hasWaiters=%v", cw.Count(), cw.HasWaiters())
	}

	if cw.WaitForInvocation(t.Context(), 5*time.Millisecond) {
		t.Fatal("expected WaitForInvocation timeout before Invoke")
	}

	done := make(chan bool, 1)
	goroutinelabels.NewGoroutine("callback-waiter-test", "wait for callback invocation").StartWithContext(t.Context(), func(ctx context.Context) error {
		done <- cw.WaitForInvocation(ctx, time.Second)
		return nil
	})

	if !WaitForCondition(t.Context(), cw.HasWaiters, time.Millisecond) {
		t.Fatal("expected waiter goroutine to register")
	}
	cw.Invoke()

	if !<-done {
		t.Fatal("expected WaitForInvocation to unblock after Invoke")
	}
	if !cw.WaitForInvocation(t.Context(), 5*time.Millisecond) {
		t.Fatal("expected immediate true when already invoked")
	}
	if cw.WaitForCount(t.Context(), 2, 5*time.Millisecond) {
		t.Fatal("expected WaitForCount(2) to time out at count 1")
	}
	cw.Invoke()
	if !cw.WaitForCount(t.Context(), 2, 50*time.Millisecond) {
		t.Fatalf("expected WaitForCount(2) to succeed, count=%d", cw.Count())
	}
}

func TestAtomicCounterAndEventCollectorAndWorkerTracker(t *testing.T) {
	t.Parallel()

	ac := NewAtomicCounter()
	if ac.Get() != 0 {
		t.Fatalf("expected 0, got %d", ac.Get())
	}
	ac.Increment()
	if ac.Get() != 1 || !ac.WaitForValue(t.Context(), 1, 50*time.Millisecond) {
		t.Fatalf("expected counter=1, got %d", ac.Get())
	}
	if ac.WaitForValue(t.Context(), 3, 5*time.Millisecond) {
		t.Fatal("expected WaitForValue(3) to time out")
	}

	ec := NewEventCollector()
	ec.Add("ev1")
	ec.Add("ev2")
	if events := ec.GetEvents(); len(events) != 2 || events[0] != "ev1" || events[1] != "ev2" {
		t.Fatalf("unexpected events: %v", events)
	}
	if ec.WaitForEvents(t.Context(), 5, 5*time.Millisecond) {
		t.Fatal("expected WaitForEvents(5) to time out")
	}
	goroutinelabels.NewGoroutine("event-collector-test", "add event asynchronously").StartWithContext(t.Context(), func(ctx context.Context) error {
		ec.Add("ev3")
		return nil
	})
	if !ec.WaitForEvents(t.Context(), 3, time.Second) {
		t.Fatal("expected WaitForEvents(3) to succeed")
	}

	wst := NewWorkerStateTracker()
	if wst.IsRunning("w1") || !wst.WaitForStopped(t.Context(), "w1", 50*time.Millisecond) {
		t.Fatal("expected worker w1 initially stopped")
	}
	if wst.WaitForRunning(t.Context(), "w1", 5*time.Millisecond) {
		t.Fatal("expected WaitForRunning to time out")
	}
	for i := 0; i < 12; i++ {
		wst.SetState("w1", i%2 == 0)
	}
	wst.SetState("w1", true)
	if !wst.IsRunning("w1") || !wst.WaitForRunning(t.Context(), "w1", 50*time.Millisecond) {
		t.Fatal("expected worker w1 running")
	}
	if wst.WaitForStopped(t.Context(), "w1", 5*time.Millisecond) {
		t.Fatal("expected WaitForStopped to time out while running")
	}
}
