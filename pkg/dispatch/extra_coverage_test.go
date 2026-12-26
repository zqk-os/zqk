package dispatch

import (
	"context"
	"errors"
	"testing"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/coordination"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
)

func TestDispatch_Run_NilItem(t *testing.T) {
	err := Run(context.Background(), nil, func(ctx context.Context) error {
		return nil
	})
	if err == nil {
		t.Fatal("expected error for nil work item")
	}
}

func TestDispatch_Run_SuccessAndError(t *testing.T) {
	item := &WorkItem{
		OperationType: "unit_test_op",
		ProjectRoot:   t.TempDir(),
		Profile:       "system",
	}

	executed := false
	err := Run(context.Background(), item, func(ctx context.Context) error {
		executed = true
		if fn := pkgctx.GetValidationProgress(ctx); fn != nil {
			fn("stage_running", "doing work")
		}
		return nil
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !executed {
		t.Fatal("expected runner to be executed")
	}

	// Runner error
	customErr := errors.New("runner failed")
	err = Run(context.Background(), item, func(ctx context.Context) error {
		return customErr
	})
	if !errors.Is(err, customErr) {
		t.Fatalf("expected custom error, got: %v", err)
	}
}

func TestProgressState_SetGet(t *testing.T) {
	state := &progressState{}
	state.set("init", "starting process")
	stage, msg := state.get()
	if stage != "init" || msg != "starting process" {
		t.Fatalf("expected ('init', 'starting process'), got (%q, %q)", stage, msg)
	}
}

func TestRunProgressHeartbeat(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	state := &progressState{}
	state.set("loading", "parsing specs")

	ec := coordination.GetCoordinator()
	var coord *coordination.Coordinator
	if c, ok := ec.(*coordination.Coordinator); ok {
		coord = c
	}
	helper := coordination.NewProgressHelper(coord, t.TempDir(), "op-1", "test_heartbeat", "system")

	ticks := make(chan time.Time)
	emitted := make(chan struct{}, 1)
	done := make(chan struct{})

	goroutinelabels.NewGoroutine("dispatch_test", "heartbeat tick driver").StartSimple(func() {
		defer close(done)
		runProgressHeartbeatWithTicks(ctx, helper, "test_heartbeat", state, ticks, func() {
			emitted <- struct{}{}
		})
	})

	triggerTick := func(stage, msg string) {
		state.set(stage, msg)
		select {
		case ticks <- time.Now():
		case <-time.After(2 * time.Second):
			t.Fatal("timed out sending heartbeat tick")
		}
		select {
		case <-emitted:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for heartbeat emission")
		}
	}

	triggerTick("loading", "parsing specs")
	triggerTick("", "only message")
	triggerTick("only_stage", "")
	triggerTick("", "")

	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for heartbeat goroutine exit")
	}

	// Also verify ticker wrapper stops cleanly on context cancellation.
	tickerCtx, tickerCancel := context.WithCancel(context.Background())
	tickerDone := make(chan struct{})
	goroutinelabels.NewGoroutine("dispatch_test", "heartbeat ticker wrapper").StartSimple(func() {
		defer close(tickerDone)
		runProgressHeartbeat(tickerCtx, helper, "test_heartbeat", state, 5*time.Millisecond)
	})
	tickerCancel()
	select {
	case <-tickerDone:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for ticker heartbeat exit")
	}

	logProgressEmitError("unit_test", nil)
	logProgressEmitError("unit_test", errors.New("synthetic telemetry error"))
}
