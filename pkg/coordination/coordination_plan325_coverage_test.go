package coordination

import (
	"context"
	"errors"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/metricsrecording"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type plan325FailingCoordinator struct {
	emitCalls atomic.Int32
	err       error
}

func (c *plan325FailingCoordinator) Emit(_ context.Context, _ *EventContext) error {
	c.emitCalls.Add(1)
	return c.err
}

func (c *plan325FailingCoordinator) Subscribe(_ OperationalEventSubscriber) string { return "" }
func (c *plan325FailingCoordinator) Unsubscribe(_ string)                          {}

type plan325FailingOpRouter struct {
	calls atomic.Int32
	err   error
}

func (r *plan325FailingOpRouter) Emit(_ context.Context, _ *OperationalEvent, _ []OperationalEventSubscriber) error {
	r.calls.Add(1)
	return r.err
}

type plan325StubStorage struct {
	storage.ObjectStorageProvider
}

func TestPlan325_Coordinator_NilGuardsAndLoggingLevels(t *testing.T) {
	t.Parallel()

	var nilCoord *Coordinator
	if !nilCoord.IsDraining() {
		t.Fatal("nil Coordinator.IsDraining() = false, want true")
	}
	nilCoord.Reset()
	if err := nilCoord.Drain(time.Millisecond); err != nil {
		t.Fatalf("nil Coordinator.Drain() = %v, want nil", err)
	}

	zeroCoord := &Coordinator{}
	if zeroCoord.getWG() == nil {
		t.Fatal("zero Coordinator.getWG() = nil")
	}

	// resolveLogLevel explicit EventContext.Level == "info".
	if got := resolveLogLevel(&EventContext{Level: "info"}, "msg", nil); got != logging.InfoLevel {
		t.Fatalf("resolveLogLevel(info) = %v, want %v", got, logging.InfoLevel)
	}

	// DefaultLoggingRouter: nil field value, explicit "message" key, expected miss vs unexpected error,
	// and all non-error log levels (debug, warn, error, info).
	lr := &DefaultLoggingRouter{}
	ctx := context.Background()
	cases := []*EventContext{
		NewEventContext("op-empty", "t", OperationStatusStart).WithEventData(nil),
		NewEventContext("op-msg", "t", OperationStatusComplete).WithEventData(&EventData{
			LoggingFields: []LoggingField{
				{Key: "nil_val", Value: nil},
				{Key: "message", Value: "explicit message"},
			},
		}).WithLevel("info"),
		NewEventContext("op-dbg", "t", OperationStatusComplete).WithLevel("debug").WithEventData(&EventData{
			LoggingFields: []LoggingField{{Key: "k", Value: "v"}},
		}),
		NewEventContext("op-warn", "t", OperationStatusComplete).WithLevel("warn").WithEventData(&EventData{
			LoggingFields: []LoggingField{{Key: "k", Value: "v"}},
		}),
		NewEventContext("op-errlvl", "t", OperationStatusComplete).WithLevel("error").WithEventData(&EventData{
			LoggingFields: []LoggingField{{Key: "k", Value: "v"}},
		}),
		NewEventContext("op-miss", "t", OperationStatusError).WithError(errors.New("object not found")).WithEventData(&EventData{
			LoggingFields: []LoggingField{{Key: "k", Value: "v"}},
		}),
		NewEventContext("op-boom", "t", OperationStatusError).WithError(errors.New("disk full")).WithEventData(&EventData{
			LoggingFields: []LoggingField{{Key: "k", Value: "v"}},
		}),
	}
	for _, ev := range cases {
		if err := lr.Emit(ctx, ev); err != nil {
			t.Fatalf("DefaultLoggingRouter.Emit(%s) = %v", ev.OperationID, err)
		}
	}
}

func TestPlan325_OperationalRouterAndSubscriberTypes(t *testing.T) {
	t.Parallel()

	ctx := context.Background()

	// DefaultOperationalRouter with non-nil coordinator and failing subscriber.
	coord := NewCoordinator(CoordinatorConfig{})
	opRouter := &DefaultOperationalRouter{coordinator: coord}
	failSub := &testCycle151Subscriber{
		id:       "sub-fail-op",
		active:   true,
		errToRet: errors.New("subscriber boom"),
	}
	evErr := NewEventContext("op-err", "type", OperationStatusError).
		WithError(errors.New("op failed")).
		WithEventData(&EventData{
			MetricsData:   map[string]any{"m": 1},
			LoggingFields: []LoggingField{{Key: "lf", Value: "v"}},
		})
	opEv := NewOperationalEvent(evErr)
	if opEv.Type != "operation.error" || opEv.Error != "op failed" {
		t.Fatalf("unexpected operational event: %+v", opEv)
	}
	if err := opRouter.Emit(ctx, opEv, []OperationalEventSubscriber{failSub}); err != nil {
		t.Fatalf("DefaultOperationalRouter.Emit = %v", err)
	}
	if err := coord.Drain(2 * time.Second); err != nil {
		t.Fatalf("coord.Drain = %v", err)
	}
	if failSub.received.Load() != 1 {
		t.Fatalf("expected failSub to receive 1 event, got %d", failSub.received.Load())
	}

	// buildOperationalEventType covers all branches including progress and unknown default.
	wantTypes := map[string]string{
		OperationStatusStart:         "operation.start",
		OperationStatusProgress:      "operation.progress",
		OperationStatusComplete:      "operation.complete",
		OperationStatusError:         "operation.error",
		OperationStatusDependencyRef: EventTypeLifecycleDependencyRef,
		"unrecognized_status":        "operation.unknown",
	}
	for status, want := range wantTypes {
		if got := buildOperationalEventType(status); got != want {
			t.Fatalf("buildOperationalEventType(%q) = %q, want %q", status, got, want)
		}
	}

	// Coordinator.Emit async operational stage with failing custom OperationalRouter (no subscribers).
	badOpRouter := &plan325FailingOpRouter{err: errors.New("op router fail")}
	cBadOp := NewCoordinator(CoordinatorConfig{OperationalRouter: badOpRouter})
	if err := cBadOp.Emit(ctx, NewEventContext("op-async", "t", OperationStatusStart).WithChannels(false, false, false, true)); err != nil {
		t.Fatalf("cBadOp.Emit = %v", err)
	}
	if err := cBadOp.Drain(2 * time.Second); err != nil {
		t.Fatalf("cBadOp.Drain = %v", err)
	}
	if badOpRouter.calls.Load() != 1 {
		t.Fatalf("expected badOpRouter to be called once, got %d", badOpRouter.calls.Load())
	}
}

func TestPlan325_MetricsStageAndRouterBoundaries(t *testing.T) {
	// Not parallel: toggles metricsrecording refcounts.
	metricsrecording.EnterAllowRecording()
	t.Cleanup(metricsrecording.LeaveAllowRecording)
	metricsrecording.EnterAllowAsyncAuditMetricsEvents()
	t.Cleanup(metricsrecording.LeaveAllowAsyncAuditMetricsEvents)

	ctx := context.Background()
	metricsRouter := &testCycle151ErrorRouter{errToReturn: errors.New("metrics boom")}
	coord := NewCoordinator(CoordinatorConfig{MetricsRouter: metricsRouter})
	ev := NewEventContext("op-metrics", "t", OperationStatusStart).WithChannels(false, false, true, false)
	if err := coord.Emit(ctx, ev); err != nil {
		t.Fatalf("coord.Emit(metrics) = %v", err)
	}
	if metricsRouter.calledCount.Load() != 1 {
		t.Fatalf("expected metrics router invoked once, got %d", metricsRouter.calledCount.Load())
	}

	// MetricPipelineRouter nil pipeline guard.
	nilMetricRouter := NewMetricPipelineRouter(nil)
	if err := nilMetricRouter.Emit(ctx, ev); err != nil {
		t.Fatalf("nil MetricPipelineRouter.Emit = %v", err)
	}

	// StorageAuditRouter fail-closed error propagation when projectRoot is a regular file.
	blocker := filepath.Join(t.TempDir(), "root-file")
	if err := fileutil.WriteSecureFile(blocker, []byte("blocker")); err != nil {
		t.Fatalf("write blocker: %v", err)
	}
	auditRouter := NewStorageAuditRouter(blocker, &plan325StubStorage{})
	var cbErr error
	auditRouter.SetCallback(func(_, _ string, err error) {
		cbErr = err
	})
	auditEv := NewEventContext("op-audit-err", "t", OperationStatusError).WithEventData(&EventData{
		AuditMetadata: map[string]any{
			objects.FieldKeyEventType: "system_config_change",
			objects.FieldKeyOperation: "test fail-closed",
			objects.FieldKeySeverity:  "high",
		},
	})
	if err := auditRouter.Emit(ctx, auditEv); err == nil {
		t.Fatal("expected fail-closed StorageAuditRouter.Emit error for file projectRoot, got nil")
	}
	if cbErr == nil {
		t.Fatal("expected audit callback to capture error")
	}
}

func TestPlan325_ProgressHelperAndAdapterErrorPaths(t *testing.T) {
	// Not parallel: swaps global coordinator.
	ctx := context.Background()

	// ProgressHelper EmitStatusChange status mapping (error, failed, completed) and resolveStatusLogLevel.
	coord := NewCoordinator(CoordinatorConfig{})
	ph := NewProgressHelper(coord, t.TempDir(), "op-ph", "type-ph", "human")
	if err := ph.EmitStatusChange(ctx, "in_progress", objects.ObjectStatusFailed, "failed msg", map[string]any{"level": "warn"}); err != nil {
		t.Fatalf("EmitStatusChange(failed) = %v", err)
	}
	if err := ph.EmitStatusChange(ctx, objects.ObjectStatusFailed, objects.ObjectStatusError, "err msg", map[string]any{"log_level": "error"}); err != nil {
		t.Fatalf("EmitStatusChange(error) = %v", err)
	}
	if err := ph.EmitStatusChange(ctx, objects.ObjectStatusError, objects.ObjectStatusCompleted, "done msg", nil); err != nil {
		t.Fatalf("EmitStatusChange(completed) = %v", err)
	}
	if err := ph.Drain(2 * time.Second); err != nil {
		t.Fatalf("ph.Drain = %v", err)
	}
	if got := resolveStatusLogLevel(map[string]any{"level": "warn"}, false); got != "warn" {
		t.Fatalf("resolveStatusLogLevel(level) = %q, want warn", got)
	}
	if got := resolveStatusLogLevel(map[string]any{"log_level": "info"}, true); got != "info" {
		t.Fatalf("resolveStatusLogLevel(log_level) = %q, want info", got)
	}

	// MetricsCollectorAdapter logs swallowed error when coordinator.Emit fails.
	failCoord := &plan325FailingCoordinator{err: errors.New("emit failed")}
	adapter := NewMetricsCollectorAdapter(failCoord)
	now := time.Now().UTC()
	adapter.EmitMetricCollected(ctx, "cas", "m-1", now.Add(-time.Second), now, nil)
	if failCoord.emitCalls.Load() != 1 {
		t.Fatalf("expected 1 emit call on failing coordinator, got %d", failCoord.emitCalls.Load())
	}

	// CoordinatorOperationCallback swallows error from custom global coordinator.
	SetGlobalCoordinator(failCoord)
	t.Cleanup(ResetGlobalCoordinator)
	cb := NewCoordinatorOperationCallback(ctx, t.TempDir(), &plan325StubStorage{}, "cb_test", "human")
	cb.OnProgress("op-cb-0", 0, 0, "zero total")
	cb.OnComplete("op-cb-0", "ok", 50*time.Millisecond)
	testkit.Eventually(t, 2*time.Second, time.Millisecond, func() bool {
		return failCoord.emitCalls.Load() >= 3
	})
}
