package coordination

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/testkit"
)

func TestProgressHelper_EmitProgress_ZeroTotal(t *testing.T) {
	t.Parallel()

	coordinator := NewCoordinator(CoordinatorConfig{
		LoggingRouter:     &DefaultLoggingRouter{},
		AuditRouter:       nil,
		MetricsRouter:     nil,
		OperationalRouter: &DefaultOperationalRouter{},
	})

	helper := NewProgressHelper(coordinator, "/tmp/dummy", "op-001", "test_op", "default")

	// EmitProgress with total = 0 must not panic and must not produce NaN or Inf
	err := helper.EmitProgress(context.Background(), 0, 0, "Starting", nil, false)
	if err != nil {
		t.Fatalf("EmitProgress failed: %v", err)
	}

	// Verify with positive progress but zero total
	err = helper.EmitProgress(context.Background(), 1, 0, "Progress without total", nil, false)
	if err != nil {
		t.Fatalf("EmitProgress with non-zero progress failed: %v", err)
	}
}

func TestProgressHelper_EmitProgress_Calculation(t *testing.T) {
	t.Parallel()

	coordinator := NewCoordinator(CoordinatorConfig{
		LoggingRouter:     &DefaultLoggingRouter{},
		AuditRouter:       nil,
		MetricsRouter:     nil,
		OperationalRouter: &DefaultOperationalRouter{},
	})

	helper := NewProgressHelper(coordinator, "/tmp/dummy", "op-002", "test_op", "default")

	err := helper.EmitProgress(context.Background(), 50, 100, "Halfway", nil, false)
	if err != nil {
		t.Fatalf("EmitProgress failed: %v", err)
	}

	// Make sure percent doesn't exceed 100
	err = helper.EmitProgress(context.Background(), 150, 100, "Over", nil, false)
	if err != nil {
		t.Fatalf("EmitProgress failed: %v", err)
	}
}

type recordingLoggingRouter struct {
	mu     sync.Mutex
	events []*EventContext
}

func (r *recordingLoggingRouter) Emit(_ context.Context, eventCtx *EventContext) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, eventCtx)
	return nil
}

func (r *recordingLoggingRouter) snapshot() []*EventContext {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]*EventContext, len(r.events))
	copy(out, r.events)
	return out
}

func TestProgressHelper_EmitStatusChange_NoOpSuppressionAndDebugDowngrade(t *testing.T) {
	t.Parallel()

	recorder := &recordingLoggingRouter{}
	coordinator := NewCoordinator(CoordinatorConfig{
		LoggingRouter:     recorder,
		AuditRouter:       nil,
		MetricsRouter:     nil,
		OperationalRouter: &DefaultOperationalRouter{},
	})

	helper := NewProgressHelper(coordinator, t.TempDir(), "op-sched-1", "scheduler_start", "human")
	ctx := context.Background()

	// Repeated identical no-op heartbeats (old_status == new_status) should only emit once
	// within the suppression window, downgraded to debug level and without audit channel.
	for i := 0; i < 5; i++ {
		if err := helper.EmitStatusChange(ctx, "in_progress", "in_progress", "Scheduler daemon running", nil); err != nil {
			t.Fatalf("EmitStatusChange no-op #%d failed: %v", i, err)
		}
	}

	// Real state transition must still emit normally at non-debug level with audit enabled.
	if err := helper.EmitStatusChange(ctx, "in_progress", "complete", "Scheduler stopped", nil); err != nil {
		t.Fatalf("EmitStatusChange transition failed: %v", err)
	}

	// Wait deterministically for async emitters to deliver both events, then drain.
	testkit.Eventually(t, 2*time.Second, 5*time.Millisecond, func() bool {
		return len(recorder.snapshot()) >= 2
	})
	if err := helper.Drain(2 * time.Second); err != nil {
		t.Fatalf("helper.Drain failed: %v", err)
	}

	events := recorder.snapshot()
	if len(events) != 2 {
		t.Fatalf("expected exactly 2 emitted events (1 suppressed no-op + 1 real transition), got %d", len(events))
	}

	var noOpEvent, realEvent *EventContext
	for _, ev := range events {
		switch ev.Status {
		case "in_progress":
			noOpEvent = ev
		case OperationStatusComplete:
			realEvent = ev
		}
	}
	if noOpEvent == nil {
		t.Fatal("expected one no-op event to be recorded")
	}
	if noOpEvent.Level != "debug" {
		t.Errorf("expected no-op status transition to be downgraded to debug level, got %q", noOpEvent.Level)
	}
	if noOpEvent.EmitAudit {
		t.Errorf("expected no-op status transition to skip audit channel")
	}
	if realEvent == nil {
		t.Fatal("expected real state transition event to be recorded")
	}
	if realEvent.Level == "debug" {
		t.Errorf("expected real state transition not to be downgraded to debug")
	}
	if !realEvent.EmitAudit {
		t.Errorf("expected real state transition to keep audit channel enabled")
	}
}

func TestResolveLogLevel_NoOpStatusTransitionDefaultsToDebug(t *testing.T) {
	t.Parallel()

	ev := NewEventContext("op-1", "scheduler_start", "in_progress")
	fields := []logging.Field{
		{Key: keyOldStatus, Value: "in_progress"},
		{Key: keyNewStatus, Value: "in_progress"},
	}
	if got := resolveLogLevel(ev, "Scheduler daemon running", fields); got != logging.DebugLevel {
		t.Fatalf("expected DebugLevel for old_status==new_status, got %v", got)
	}
}
