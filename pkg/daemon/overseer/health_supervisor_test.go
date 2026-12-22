package overseer

import (
	"context"
	"errors"
	"os/exec"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/observability"
	"github.com/zqk-os/zqk/pkg/testkit"
)

func TestSupervisor_HealthMonitorTransitionsSnapshotAndTelemetry(t *testing.T) {
	t.Cleanup(observability.ResetDefaultFactoryForTest)
	observability.ResetDefaultFactoryForTest()
	observability.EnableDefaultTelemetry(true)

	sup, reg, projectRoot := newTestSupervisorWithDisabledDefaults(t)
	require.NotNil(t, sup.HealthMonitor())

	require.NoError(t, reg.Set(&DaemonSpec{
		Name:          "probe-worker",
		Command:       []string{"probe-worker"},
		DesiredState:  DesiredStateEnabled,
		RestartPolicy: RestartPolicyNever,
		BackoffMin:    20 * time.Millisecond,
		BackoffMax:    100 * time.Millisecond,
	}))
	sup.SetCommandExecutor(func(ctx context.Context, _ string, _ ...string) *exec.Cmd {
		return testkit.ManagedCommand(t, ctx, "/bin/sh", "-c", `trap 'exit 0' TERM; while true; do sleep 0.05; done`)
	})

	var failProbe atomic.Bool
	sup.RegisterHealthProbe("probe-worker", func(ctx context.Context) error {
		if failProbe.Load() {
			return errors.New("probe endpoint unreachable")
		}
		return nil
	})

	ctx := context.Background()
	t.Cleanup(func() {
		stopCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if err := sup.Stop(stopCtx); err != nil {
			t.Errorf("supervisor stop failed: %v", err)
		}
	})

	// 1. Initial reconcile launches daemon and evaluates probe -> healthy.
	require.NoError(t, sup.Reconcile(ctx))
	st, err := sup.GetStatus("probe-worker")
	require.NoError(t, err)
	assert.Equal(t, ActualStateRunning, st.ActualState)
	assert.Equal(t, HealthStateHealthy, st.HealthState)
	assert.Equal(t, 0, st.HealthFailureCount)

	// 2. Failing probe transitions healthy -> degraded (1) -> degraded (2) -> unhealthy (3).
	failProbe.Store(true)

	require.NoError(t, sup.Reconcile(ctx))
	st, err = sup.GetStatus("probe-worker")
	require.NoError(t, err)
	assert.Equal(t, HealthStateDegraded, st.HealthState)
	assert.Equal(t, 1, st.HealthFailureCount)

	require.NoError(t, sup.Reconcile(ctx))
	st, err = sup.GetStatus("probe-worker")
	require.NoError(t, err)
	assert.Equal(t, HealthStateDegraded, st.HealthState)
	assert.Equal(t, 2, st.HealthFailureCount)

	require.NoError(t, sup.Reconcile(ctx))
	st, err = sup.GetStatus("probe-worker")
	require.NoError(t, err)
	assert.Equal(t, HealthStateUnhealthy, st.HealthState)
	assert.Equal(t, 3, st.HealthFailureCount)

	// 3. HealthState and HealthFailureCount persist into OverseerStatusSnapshot.
	sup.writeStatusSnapshot(true)
	snap, err := ReadOverseerStatusFile(projectRoot)
	require.NoError(t, err)
	var found *DaemonStatus
	for i := range snap.Daemons {
		if snap.Daemons[i].Name == "probe-worker" {
			found = &snap.Daemons[i]
			break
		}
	}
	require.NotNil(t, found, "probe-worker must appear in persisted OverseerStatusSnapshot")
	assert.Equal(t, HealthStateUnhealthy, found.HealthState)
	assert.Equal(t, 3, found.HealthFailureCount)

	// 4. Probe recovery restores healthy state and resets failure count.
	failProbe.Store(false)
	require.NoError(t, sup.Reconcile(ctx))
	st, err = sup.GetStatus("probe-worker")
	require.NoError(t, err)
	assert.Equal(t, HealthStateHealthy, st.HealthState)
	assert.Equal(t, 0, st.HealthFailureCount)

	// 5. Disabling stops daemon and emits daemon_stop telemetry.
	require.NoError(t, sup.Disable(ctx, "probe-worker"))

	// 6. Verify structured overseer telemetry recorded launch, health check, and stop.
	allTelemetry := observability.SnapshotAll()
	overseerRecs := allTelemetry["overseer"]
	require.NotEmpty(t, overseerRecs, "expected overseer telemetry records when default telemetry enabled")
	ops := make(map[string]int)
	for _, rec := range overseerRecs {
		ops[rec.Operation]++
	}
	assert.GreaterOrEqual(t, ops["daemon_launch"], 1, "expected daemon_launch telemetry")
	assert.GreaterOrEqual(t, ops["daemon_health_check"], 5, "expected daemon_health_check telemetry")
	assert.GreaterOrEqual(t, ops["daemon_stop"], 1, "expected daemon_stop telemetry")
}

func TestSupervisor_DaemonExitTelemetryOnCrash(t *testing.T) {
	t.Cleanup(observability.ResetDefaultFactoryForTest)
	observability.ResetDefaultFactoryForTest()
	observability.EnableDefaultTelemetry(true)

	sup, reg, _ := newTestSupervisorWithDisabledDefaults(t)
	require.NoError(t, reg.Set(&DaemonSpec{
		Name:          "crash-worker",
		Command:       []string{"crash-worker"},
		DesiredState:  DesiredStateEnabled,
		RestartPolicy: RestartPolicyOnFailure,
		BackoffMin:    5 * time.Second,
		BackoffMax:    10 * time.Second,
	}))
	sup.SetCommandExecutor(func(ctx context.Context, _ string, _ ...string) *exec.Cmd {
		return testkit.ManagedCommand(t, ctx, "/bin/sh", "-c", "exit 2")
	})

	require.NoError(t, sup.Reconcile(context.Background()))

	require.Eventually(t, func() bool {
		recs := observability.SnapshotAll()["overseer"]
		for _, rec := range recs {
			if rec.Operation == "daemon_exit" && rec.Fields["daemon"] == "crash-worker" && !rec.Success {
				return true
			}
		}
		return false
	}, 3*time.Second, 15*time.Millisecond, "expected daemon_exit telemetry on unexpected daemon crash")
}

func TestSupervisor_SlowProbeNeverDeadlocksSupervisorLock(t *testing.T) {
	sup, reg, _ := newTestSupervisorWithDisabledDefaults(t)
	require.NoError(t, reg.Set(&DaemonSpec{
		Name:          "slow-probe-worker",
		Command:       []string{"slow-probe-worker"},
		DesiredState:  DesiredStateEnabled,
		RestartPolicy: RestartPolicyNever,
		BackoffMin:    20 * time.Millisecond,
		BackoffMax:    100 * time.Millisecond,
	}))
	sup.SetCommandExecutor(func(ctx context.Context, _ string, _ ...string) *exec.Cmd {
		return testkit.ManagedCommand(t, ctx, "/bin/sh", "-c", `trap 'exit 0' TERM; while true; do sleep 0.05; done`)
	})

	t.Cleanup(func() {
		stopCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if err := sup.Stop(stopCtx); err != nil {
			t.Errorf("supervisor stop failed: %v", err)
		}
	})

	// Launch first with no probe so the daemon is running cleanly.
	require.NoError(t, sup.Reconcile(context.Background()))

	// Now register a blocking probe that waits on a channel until released.
	probeStarted := make(chan struct{}, 1)
	releaseProbe := make(chan struct{})
	sup.RegisterHealthProbe("slow-probe-worker", func(ctx context.Context) error {
		select {
		case probeStarted <- struct{}{}:
		default:
		}
		select {
		case <-releaseProbe:
			return errors.New("delayed probe failure")
		case <-ctx.Done():
			return ctx.Err()
		}
	})

	reconcileDone := make(chan error, 1)
	goroutinelabels.NewGoroutine("overseer_slow_probe_reconcile", "reconcile with blocking probe").
		StartSimple(func() {
			reconcileDone <- sup.Reconcile(context.Background())
		})

	select {
	case <-probeStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("blocking probe never started")
	}

	// While the probe is blocked in-flight, GetStatus and GetAllStatuses must return
	// immediately because CheckHealth executes strictly outside s.mu.
	statusDone := make(chan error, 1)
	goroutinelabels.NewGoroutine("overseer_status_during_slow_probe", "verify GetStatus does not block behind probe").
		StartSimple(func() {
			st, err := sup.GetStatus("slow-probe-worker")
			if err != nil {
				statusDone <- err
				return
			}
			if st.ActualState != ActualStateRunning {
				statusDone <- errors.New("expected running state while probe in flight")
				return
			}
			if len(sup.GetAllStatuses()) == 0 {
				statusDone <- errors.New("expected non-empty statuses while probe in flight")
				return
			}
			statusDone <- nil
		})

	select {
	case err := <-statusDone:
		require.NoError(t, err)
	case <-time.After(2 * time.Second):
		close(releaseProbe)
		t.Fatal("Supervisor.GetStatus deadlocked while health probe was in flight")
	}

	close(releaseProbe)

	select {
	case err := <-reconcileDone:
		require.NoError(t, err)
	case <-time.After(3 * time.Second):
		t.Fatal("Reconcile did not finish after releasing slow probe")
	}

	st, err := sup.GetStatus("slow-probe-worker")
	require.NoError(t, err)
	assert.Equal(t, HealthStateDegraded, st.HealthState)
	assert.Equal(t, 1, st.HealthFailureCount)
}
