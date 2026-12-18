package overseer

import (
	"context"
	"os/exec"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/testkit"
)

// TestSupervisor_RestartUnblockedBeforeExitMonitorCriticalSection guards F-CONC-004
// lock-ordering: Restart/terminateProcessesAndWait must observe proc.exited as soon as
// cmd.Wait returns, without waiting for monitorProcessExit to finish status mutation
// under s.mu (which would nest behind reconcileMu and stall the supervisor loop).
func TestSupervisor_RestartUnblockedBeforeExitMonitorCriticalSection(t *testing.T) {
	sup, reg, _ := newTestSupervisorWithDisabledDefaults(t)
	require.NoError(t, reg.Set(&DaemonSpec{
		Name:          "hold-worker",
		Command:       []string{"hold-worker"},
		DesiredState:  DesiredStateEnabled,
		RestartPolicy: RestartPolicyAlways,
		BackoffMin:    20 * time.Millisecond,
		BackoffMax:    200 * time.Millisecond,
	}))

	sup.SetCommandExecutor(func(ctx context.Context, _ string, _ ...string) *exec.Cmd {
		// Trap TERM briefly so Restart's TerminateGroup is exercised before Wait returns.
		return testkit.ManagedCommand(t, ctx, "/bin/sh", "-c", `trap 'sleep 0.02; exit 0' TERM; while true; do sleep 0.05; done`)
	})

	holdEntered := make(chan struct{}, 1)
	releaseHold := make(chan struct{})
	var holdCalls atomic.Int32
	sup.SetExitMonitorHold(func() {
		if holdCalls.Add(1) != 1 {
			return
		}
		select {
		case holdEntered <- struct{}{}:
		default:
		}
		<-releaseHold
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	require.NoError(t, sup.Start(ctx, 20*time.Millisecond))

	require.Eventually(t, func() bool {
		st, err := sup.GetStatus("hold-worker")
		return err == nil && st.ActualState == ActualStateRunning && st.PID > 0
	}, 2*time.Second, 15*time.Millisecond)

	restartDone := make(chan error, 1)
	goroutinelabels.NewGoroutine("overseer_restart_hold_test", "concurrent Restart while exit monitor holds").
		StartSimple(func() {
			restartDone <- sup.Restart(ctx, "hold-worker")
		})

	select {
	case <-holdEntered:
	case <-time.After(5 * time.Second):
		t.Fatal("exit monitor hold hook never entered after Wait")
	}

	// While the exit monitor is deliberately stalled post-Wait, Restart must already
	// have observed exited and returned (or at least not be blocked on that channel).
	select {
	case err := <-restartDone:
		require.NoError(t, err, "Restart must complete without waiting for exit-monitor critical section")
	case <-time.After(2 * time.Second):
		close(releaseHold)
		t.Fatal("Restart deadlocked behind monitorProcessExit critical section (F-CONC-004)")
	}

	close(releaseHold)

	require.Eventually(t, func() bool {
		st, err := sup.GetStatus("hold-worker")
		return err == nil && st.ActualState == ActualStateRunning && st.PID > 0
	}, 2*time.Second, 15*time.Millisecond)
}

// TestSupervisor_ConcurrentRestartStatus_RaceFree hammers Restart against status
// readers and natural exit monitors under the race detector.
func TestSupervisor_ConcurrentRestartStatus_RaceFree(t *testing.T) {
	sup, reg, _ := newTestSupervisorWithDisabledDefaults(t)
	require.NoError(t, reg.Set(&DaemonSpec{
		Name:          "race-worker",
		Command:       []string{"race-worker"},
		DesiredState:  DesiredStateEnabled,
		RestartPolicy: RestartPolicyAlways,
		BackoffMin:    10 * time.Millisecond,
		BackoffMax:    100 * time.Millisecond,
	}))

	sup.SetCommandExecutor(func(ctx context.Context, _ string, _ ...string) *exec.Cmd {
		return testkit.ManagedCommand(t, ctx, "/bin/sh", "-c", `trap 'exit 0' TERM; while true; do sleep 0.02; done`)
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	require.NoError(t, sup.Start(ctx, 15*time.Millisecond))

	require.Eventually(t, func() bool {
		st, err := sup.GetStatus("race-worker")
		return err == nil && st.ActualState == ActualStateRunning && st.PID > 0
	}, 2*time.Second, 10*time.Millisecond)

	var wg sync.WaitGroup
	errCh := make(chan error, 32)
	start := make(chan struct{})

	for i := 0; i < 4; i++ {
		wg.Add(1)
		goroutinelabels.NewGoroutine("overseer_restart_race_writer", "concurrent Restart stress").
			StartSimple(func() {
				defer wg.Done()
				<-start
				for j := 0; j < 5; j++ {
					if err := sup.Restart(ctx, "race-worker"); err != nil {
						errCh <- err
						return
					}
				}
			})
	}
	for i := 0; i < 4; i++ {
		wg.Add(1)
		goroutinelabels.NewGoroutine("overseer_restart_race_reader", "concurrent GetStatus stress").
			StartSimple(func() {
				defer wg.Done()
				<-start
				for j := 0; j < 40; j++ {
					if _, err := sup.GetStatus("race-worker"); err != nil {
						errCh <- err
						return
					}
					_ = sup.GetAllStatuses()
				}
			})
	}

	close(start)
	wg.Wait()
	close(errCh)
	for err := range errCh {
		require.NoError(t, err)
	}

	st, err := sup.GetStatus("race-worker")
	require.NoError(t, err)
	assert.Equal(t, DesiredStateEnabled, st.DesiredState)
	assert.Contains(t, []ActualState{ActualStateRunning, ActualStateBackoff}, st.ActualState)
}
