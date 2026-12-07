package scheduler

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// RunningJobLease records a live subprocess launched by the scheduler on disk
// under .zqk/scheduler/running_jobs/<job_id>.json so a restarted scheduler can
// detect crash-interrupted jobs, reap orphaned process groups, and prevent
// duplicate re-execution of one-time jobs (issue #1919).
type RunningJobLease struct {
	JobID             string `json:"job_id"`
	ExecutionMode     string `json:"execution_mode,omitempty"`
	PID               int    `json:"pid"`
	PGID              int    `json:"pgid"`
	SchedulerPID      int    `json:"scheduler_pid"`
	StartedAt         string `json:"started_at"`
	MaxRuntimeSeconds int    `json:"max_runtime_seconds,omitempty"`
}

func runningJobLeaseDir(projectRoot string) string {
	return filepath.Join(projectRoot, paths.ProjectDataDir, "scheduler", "running_jobs")
}

func runningJobLeasePath(projectRoot, jobID string) string {
	safeID := strings.NewReplacer("/", "_", "\\", "_", "..", "_").Replace(jobID)
	return filepath.Join(runningJobLeaseDir(projectRoot), safeID+".json")
}

func writeRunningJobLease(projectRoot string, lease RunningJobLease) error {
	if projectRoot == emptyValue || lease.JobID == emptyValue || lease.PID <= 0 {
		return nil
	}
	dir := runningJobLeaseDir(projectRoot)
	if err := fileutil.MkdirAll(dir, paths.DirPerm755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(lease, "", "  ")
	if err != nil {
		return err
	}
	return fileutil.WriteFile(runningJobLeasePath(projectRoot, lease.JobID), data, paths.FilePerm644)
}

func removeRunningJobLease(projectRoot, jobID string) {
	if projectRoot == emptyValue || jobID == emptyValue {
		return
	}
	_ = fileutil.Remove(runningJobLeasePath(projectRoot, jobID))
}

func reapOrphanedProcessGroup(pid, pgid int) bool {
	selfPID := os.Getpid()
	target := 0
	if pgid > 1 && pgid != selfPID {
		target = -pgid
	} else if pid > 1 && pid != selfPID {
		target = pid
	}
	if target == 0 {
		return false
	}
	// Probe liveness with signal 0.
	if err := killPID(target, syscall.Signal(0)); err != nil {
		return false
	}
	_ = killPID(target, syscall.SIGTERM)
	deadline := time.Now().Add(250 * time.Millisecond)
	for time.Now().Before(deadline) {
		if err := killPID(target, syscall.Signal(0)); err != nil {
			return true
		}
		time.Sleep(25 * time.Millisecond)
	}
	_ = killPID(target, syscall.SIGKILL)
	return true
}

// reconcileCrashRecoveredRunningJobs scans persisted running-job leases left behind
// by a previous crashed scheduler process, reaps any surviving orphaned process groups,
// removes stale lease files, and returns the map of affected job IDs.
func (s *Scheduler) reconcileCrashRecoveredRunningJobs(_ context.Context) map[string]RunningJobLease {
	recovered := make(map[string]RunningJobLease)
	if s == nil {
		return recovered
	}
	projectRoot := s.getProjectRoot()
	if projectRoot == emptyValue {
		return recovered
	}
	dir := runningJobLeaseDir(projectRoot)
	entries, err := fileutil.ReadDir(dir)
	if err != nil {
		return recovered
	}

	selfPID := os.Getpid()
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		leaseFile := filepath.Join(dir, entry.Name())
		raw, readErr := fileutil.ReadFile(leaseFile)
		if readErr != nil {
			continue
		}
		var lease RunningJobLease
		if unmarshalErr := json.Unmarshal(raw, &lease); unmarshalErr != nil {
			_ = fileutil.Remove(leaseFile)
			continue
		}
		if lease.JobID == emptyValue {
			_ = fileutil.Remove(leaseFile)
			continue
		}
		// Never touch leases owned by this live scheduler process.
		if lease.SchedulerPID == selfPID {
			continue
		}

		reaped := reapOrphanedProcessGroup(lease.PID, lease.PGID)
		_ = fileutil.Remove(leaseFile)
		recovered[lease.JobID] = lease

		if s.logger != nil {
			s.logger.Warn("scheduler_crash_recovery_reconciled_running_job",
				logging.JobIDField(lease.JobID),
				logging.Int("orphaned_pid", lease.PID),
				logging.Int("orphaned_pgid", lease.PGID),
				logging.Int("previous_scheduler_pid", lease.SchedulerPID),
				logging.Bool("orphaned_reaped", reaped),
				logging.String("started_at", lease.StartedAt),
			)
		}
	}
	return recovered
}
