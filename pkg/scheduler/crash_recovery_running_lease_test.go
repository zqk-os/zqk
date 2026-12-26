package scheduler

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/execwrap"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	orphanReapTestTimeout      = 2 * time.Second
	orphanReapTestPollInterval = 10 * time.Millisecond
)

func TestRunningJobLease_ReconcileReapsOrphanedProcessGroupAndRemovesLease(t *testing.T) {
	tmpRoot := t.TempDir()

	// Spawn a real child process in its own process group to simulate an orphaned
	// one-time job surviving a SIGKILL of a previous scheduler daemon (issue #1919).
	cmd := execwrap.Command("/bin/sh", "-c", "sleep 60")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatalf("failed to start child process: %v", err)
	}
	orphanPID := cmd.Process.Pid
	var waited bool
	t.Cleanup(func() {
		if waited {
			return
		}
		if killErr := killPID(-orphanPID, syscall.SIGKILL); killErr != nil && !errors.Is(killErr, syscall.ESRCH) {
			t.Errorf("cleanup killPID(-%d, SIGKILL) failed: %v", orphanPID, killErr)
		}
		if waitErr := cmd.Wait(); waitErr != nil {
			var exitErr *exec.ExitError
			if !errors.As(waitErr, &exitErr) {
				t.Errorf("cleanup cmd.Wait failed: %v", waitErr)
			}
		}
	})

	// Confirm the child process group is alive before reconciliation.
	if err := killPID(-orphanPID, syscall.Signal(0)); err != nil {
		t.Fatalf("expected child process group %d to be alive before reconcile: %v", orphanPID, err)
	}

	startedAt := time.Now().UTC().Add(-10 * time.Second).Format(time.RFC3339)
	jobID := "SCH-ISSUE-1919-ORPHAN"
	if err := writeRunningJobLease(tmpRoot, RunningJobLease{
		JobID:             jobID,
		ExecutionMode:     ExecutionModeOneTime,
		PID:               orphanPID,
		PGID:              orphanPID,
		SchedulerPID:      999999, // Previous crashed scheduler PID
		StartedAt:         startedAt,
		MaxRuntimeSeconds: 600,
	}); err != nil {
		t.Fatalf("writeRunningJobLease failed: %v", err)
	}

	leasePath := runningJobLeasePath(tmpRoot, jobID)
	if _, err := fileutil.Stat(leasePath); err != nil {
		t.Fatalf("expected lease file to exist at %s: %v", leasePath, err)
	}

	sched := &Scheduler{projectRoot: tmpRoot}
	recovered := sched.reconcileCrashRecoveredRunningJobs(context.Background())

	lease, ok := recovered[jobID]
	if !ok {
		t.Fatalf("expected %s to be returned in crash-recovered map, got %+v", jobID, recovered)
	}
	if lease.ExecutionMode != ExecutionModeOneTime {
		t.Errorf("expected execution_mode=%q, got %q", ExecutionModeOneTime, lease.ExecutionMode)
	}
	if lease.StartedAt != startedAt {
		t.Errorf("expected started_at=%q, got %q", startedAt, lease.StartedAt)
	}

	// Wait for the direct child to be reaped by our test harness so it doesn't linger as a zombie.
	waited = true
	if waitErr := cmd.Wait(); waitErr != nil {
		var exitErr *exec.ExitError
		if !errors.As(waitErr, &exitErr) {
			t.Fatalf("unexpected error waiting for terminated orphan child: %v", waitErr)
		}
	}

	// Grandchild processes (e.g. sleep 60 spawned by /bin/sh) may take a few milliseconds
	// after SIGKILL to finish kernel teardown; poll deterministically with a bounded deadline.
	if err := waitUntilProcessGroupGone(
		context.Background(),
		orphanReapTestTimeout,
		orphanReapTestPollInterval,
		func() error { return killPID(-orphanPID, syscall.Signal(0)) },
	); err != nil {
		t.Fatalf("expected orphaned process group %d to be terminated by crash recovery: %v", orphanPID, err)
	}

	if _, err := fileutil.Stat(leasePath); err == nil {
		t.Fatalf("expected lease file %s to be removed after reconciliation", leasePath)
	}
}

func TestRunningJobLease_WaitUntilProcessGroupGoneFailsClosedOnTimeout(t *testing.T) {
	t.Run("timeout_when_pgroup_remains_alive", func(t *testing.T) {
		var polls atomic.Int32
		err := waitUntilProcessGroupGone(
			context.Background(),
			60*time.Millisecond,
			10*time.Millisecond,
			func() error {
				polls.Add(1)
				return nil
			},
		)
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("expected context.DeadlineExceeded when pgroup remains alive, got %v", err)
		}
		if polls.Load() < 2 {
			t.Fatalf("expected bounded ticker polling (>=2 probes), got %d", polls.Load())
		}
	})

	t.Run("succeeds_once_probe_returns_esrch", func(t *testing.T) {
		var polls atomic.Int32
		err := waitUntilProcessGroupGone(
			context.Background(),
			500*time.Millisecond,
			10*time.Millisecond,
			func() error {
				if polls.Add(1) < 3 {
					return nil
				}
				return syscall.ESRCH
			},
		)
		if err != nil {
			t.Fatalf("expected nil once probe returned ESRCH, got %v", err)
		}
		if polls.Load() != 3 {
			t.Fatalf("expected exactly 3 probes before exit, got %d", polls.Load())
		}
	})

	t.Run("non_positive_timeout_fails_closed", func(t *testing.T) {
		err := waitUntilProcessGroupGone(context.Background(), 0, 10*time.Millisecond, func() error { return nil })
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("expected context.DeadlineExceeded for non-positive timeout, got %v", err)
		}
	})

	t.Run("canceled_context_fails_closed", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		err := waitUntilProcessGroupGone(ctx, 500*time.Millisecond, 10*time.Millisecond, func() error { return nil })
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled for canceled context, got %v", err)
		}
	})

	t.Run("nil_probe_returns_error", func(t *testing.T) {
		if err := waitUntilProcessGroupGone(context.Background(), 50*time.Millisecond, 10*time.Millisecond, nil); err == nil {
			t.Fatalf("expected error for nil probe")
		}
	})
}

func TestRunningJobLease_IgnoresCurrentSchedulerPID(t *testing.T) {
	tmpRoot := t.TempDir()
	jobID := "SCH-ISSUE-1919-OWN-PID"
	if err := writeRunningJobLease(tmpRoot, RunningJobLease{
		JobID:         jobID,
		ExecutionMode: ExecutionModeOneTime,
		PID:           os.Getpid(),
		PGID:          os.Getpid(),
		SchedulerPID:  os.Getpid(),
		StartedAt:     time.Now().UTC().Format(time.RFC3339),
	}); err != nil {
		t.Fatalf("writeRunningJobLease failed: %v", err)
	}

	sched := &Scheduler{projectRoot: tmpRoot}
	recovered := sched.reconcileCrashRecoveredRunningJobs(context.Background())
	if len(recovered) != 0 {
		t.Fatalf("expected current-PID lease to be ignored, got %+v", recovered)
	}
	if _, err := fileutil.Stat(runningJobLeasePath(tmpRoot, jobID)); err != nil {
		t.Fatalf("expected current-PID lease file to remain intact: %v", err)
	}
	removeRunningJobLease(tmpRoot, jobID)
	if _, err := fileutil.Stat(runningJobLeasePath(tmpRoot, jobID)); err == nil {
		t.Fatalf("expected removeRunningJobLease to delete lease file")
	}
}
