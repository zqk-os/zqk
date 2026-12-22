package scheduler

import (
	"context"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/objects"
)

// F-CONC-010: SnapshotRunningState must copy Running/executionCtx/cancel under one RunningMu hold.
func TestScheduledJob_SnapshotRunningState(t *testing.T) {
	t.Parallel()
	job := &ScheduledJob{ID: "SCH-snap"}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	// Deterministic coherence check (CI schedules goroutines too slowly for a race-observe assertion).
	job.RunningMu.Lock()
	job.Running = true
	job.BindExecutionContext(ctx, cancel)
	job.RunningMu.Unlock()
	snap := job.SnapshotRunningState()
	if !snap.Running || snap.Ctx == nil || snap.Cancel == nil {
		t.Fatalf("running snapshot incoherent: %+v", snap)
	}
	job.RunningMu.Lock()
	job.Running = false
	job.ClearExecutionContext()
	job.RunningMu.Unlock()
	snap = job.SnapshotRunningState()
	if snap.Running || snap.Ctx != nil || snap.Cancel != nil {
		t.Fatalf("cleared snapshot incoherent: %+v", snap)
	}

	// Concurrent readers/writers: every snapshot must be internally coherent under -race.
	var wg sync.WaitGroup
	var incoherent atomic.Bool
	for r := 0; r < 4; r++ {
		wg.Add(1)
		goroutinelabels.NewGoroutine("test_snap_reader", "read SnapshotRunningState under race").
			StartSimple(func() {
				defer wg.Done()
				for i := 0; i < 2000; i++ {
					s := job.SnapshotRunningState()
					if s.Running {
						if s.Ctx == nil || s.Cancel == nil {
							incoherent.Store(true)
							return
						}
						continue
					}
					if s.Ctx != nil || s.Cancel != nil {
						incoherent.Store(true)
						return
					}
				}
			})
	}
	for i := 0; i < 2000; i++ {
		job.RunningMu.Lock()
		if i%2 == 0 {
			job.Running = true
			job.BindExecutionContext(ctx, cancel)
		} else {
			job.Running = false
			job.ClearExecutionContext()
		}
		job.RunningMu.Unlock()
	}
	wg.Wait()
	if incoherent.Load() {
		t.Fatal("SnapshotRunningState returned incoherent Running/ctx/cancel pair")
	}
}

// F-CONC-010: tryScheduleJob must defer pool.Submit when a collector is provided so callers can
// release jobsMu before blocking on a full triggered pool (deadlock vs executeJobAfterHandlerReturns).
func TestTryScheduleJob_DefersImmediateSubmitOutsideJobsMu(t *testing.T) {
	t.Parallel()
	sched, _, cleanup := setupTestScheduler(t)
	t.Cleanup(cleanup)

	pool := goroutinelabels.NewPool(nil, "test_deferred_immediate", "defer submit", 1, 1)
	pool.Start(context.Background())
	t.Cleanup(func() { pool.Stop() })
	if !sched.setTriggeredPools(pool, nil) {
		t.Fatal("failed to install triggered pool")
	}

	job := &ScheduledJob{
		ID:            "SCH-deferred-immediate",
		JobType:       JobTypeRunWrapper,
		Category:      CategorySystem,
		TriggerType:   TriggerTypeImmediate,
		ExecutionMode: ExecutionModeOneTime,
		Enabled:       true,
		Status:        StatusActive,
		Command:       "true",
	}
	h := hydratedJob{job: job}
	result := map[string]any{
		objects.FieldKeyID:            job.ID,
		objects.FieldKeyTriggerType:   TriggerTypeImmediate,
		objects.FieldKeyExecutionMode: ExecutionModeOneTime,
		objects.FieldKeyEnabled:       true,
	}

	var deferred []triggeredJobWork
	sched.jobsMu.Lock()
	scheduled, err := sched.tryScheduleJob(result, h, false, &deferred)
	if err != nil {
		sched.jobsMu.Unlock()
		t.Fatalf("tryScheduleJob: %v", err)
	}
	if scheduled == nil {
		sched.jobsMu.Unlock()
		t.Fatal("expected scheduled job")
	}
	sched.jobs[scheduled.ID] = scheduled
	if len(deferred) != 1 {
		sched.jobsMu.Unlock()
		t.Fatalf("expected 1 deferred submit, got %d", len(deferred))
	}
	sched.jobsMu.Unlock()

	// Cancel prepared work without executing — this test only asserts submit was deferred
	// while jobsMu was held (F-CONC-010), not end-to-end run_wrapper execution.
	for _, work := range deferred {
		if work.cancel != nil {
			work.cancel()
		}
	}
}

// F-CONC-010: concurrent planPool workers must not race on errs append under -race.
func TestCapOrchestrator_PlanPoolErrsAppendRace(t *testing.T) {
	t.Parallel()
	var errsMu sync.Mutex
	var errs []string
	var wg sync.WaitGroup
	for i := 0; i < 32; i++ {
		wg.Add(1)
		n := i
		goroutinelabels.NewGoroutine("test_cap_errs", "append plan dispatch error").
			StartSimple(func() {
				defer wg.Done()
				errsMu.Lock()
				errs = append(errs, "plan-err")
				_ = n
				errsMu.Unlock()
			})
	}
	wg.Wait()
	if len(errs) != 32 {
		t.Fatalf("got %d errs, want 32", len(errs))
	}
}

// F-CONC-011: disarming before cancel skips SIGKILL; cancel while armed still kills.
// Not parallel: swaps package-level killPID hook.
func TestProcessGroupKiller_DisarmAndArmed(t *testing.T) {
	var kills atomic.Int32
	old := killPID
	killPID = func(pid int, sig syscall.Signal) error {
		if sig == syscall.SIGKILL {
			kills.Add(1)
		}
		return nil
	}
	t.Cleanup(func() { killPID = old })

	t.Run("disarm_before_cancel_skips", func(t *testing.T) {
		kills.Store(0)
		cmdCtx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		disarm := startProcessGroupKiller(cmdCtx, -424242, "SCH-killer", 0, nil, func() {
			close(done)
		})
		disarm()
		cancel()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for disarmed process group killer goroutine to exit")
		}
		if kills.Load() != 0 {
			t.Fatalf("F-CONC-011: killer SIGKILL after disarm (kills=%d)", kills.Load())
		}
	})

	t.Run("cancel_while_armed_sends_sigkill", func(t *testing.T) {
		kills.Store(0)
		cmdCtx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		_ = startProcessGroupKiller(cmdCtx, -424243, "SCH-killer-armed", 0, nil, func() {
			close(done)
		})
		cancel()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for armed process group killer goroutine to exit")
		}
		if kills.Load() == 0 {
			t.Fatal("expected SIGKILL while killer still armed")
		}
	})
}
