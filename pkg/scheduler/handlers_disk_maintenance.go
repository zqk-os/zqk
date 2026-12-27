package scheduler

import (
	"context"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/diskmaint"
	"github.com/zqk-os/zqk/pkg/errfmt"
)

// Log events for the disk_maintenance cleanup step (POL-CODE-007 stable keys).
const (
	LogEventDiskMaintenanceDone        = JobTypeCleanup + "_disk_maintenance_done"
	LogEventDiskMaintenanceLowSpace    = JobTypeCleanup + "_disk_maintenance_low_space"
	LogEventDiskMaintenanceInterrupted = JobTypeCleanup + "_disk_maintenance_interrupted"
)

// runDiskMaintenanceStep runs `zqk system disk-maintenance` in-process.
// Params: dry_run (bool), ignore_threshold (bool), only (list of caches,
// scratch, worktrees). Free space still below the threshold, or a run cut
// short by the job's context, fails the step so the job shows up as failed.
func (h *CleanupConfigHandler) runDiskMaintenanceStep(ctx context.Context, job *ScheduledJob, params map[string]any) error {
	only, err := diskmaint.ParseOnly(strSliceParam(params, "only"))
	if err != nil {
		return err
	}
	cfg, err := diskmaint.LoadConfig(h.projectRoot)
	if err != nil {
		return errfmt.Newf("load maintenance.disk config").Wrap(err)
	}
	run := h.diskMaintenance
	if run == nil {
		run = diskmaint.Run
	}
	rep, err := run(ctx, diskmaint.Options{
		ProjectRoot: h.projectRoot, Config: cfg, Only: only,
		DryRun:          boolParam(params, "dry_run"),
		IgnoreThreshold: boolParam(params, "ignore_threshold"),
		TaskStatus:      diskmaint.StorageTaskStatus(h.storage, pkgctx.NewSystemSecurityContext()),
	})
	if err != nil {
		return err
	}
	jobID := ""
	if job != nil {
		jobID = job.ID
	}
	if repErr := rep.Err(); repErr != nil {
		event := LogEventDiskMaintenanceLowSpace
		if !rep.StillLow {
			event = LogEventDiskMaintenanceInterrupted
		}
		SLog(h.logger).Error(event, repErr).JobID(jobID).Log()
		return repErr
	}
	SLog(h.logger).Info(LogEventDiskMaintenanceDone).
		JobID(jobID).
		Int("level", rep.Level).
		Int("reclaimed_bytes", int(rep.ReclaimedBytes)).
		Int("free_after_bytes", int(rep.FreeAfter)).
		Bool("dry_run", rep.DryRun).
		Log()
	return nil
}
