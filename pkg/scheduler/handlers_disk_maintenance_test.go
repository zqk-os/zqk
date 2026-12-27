package scheduler

import (
	"context"
	"path/filepath"
	"slices"
	"testing"

	"github.com/zqk-os/zqk/pkg/cli/rootruntime"
	"github.com/zqk-os/zqk/pkg/diskmaint"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// diskMaintenanceStepHandler writes a cleanup config with one disk_maintenance
// step and replaces the maintenance run so no real disk is touched.
func diskMaintenanceStepHandler(t *testing.T, step string, rep *diskmaint.Report) (*CleanupConfigHandler, *[]diskmaint.Options) {
	t.Helper()
	dir := t.TempDir()
	cleanupDir := filepath.Join(dir, paths.ProjectDataDir, paths.CleanupSubdir)
	if err := fileutil.MkdirAll(cleanupDir, paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(filepath.Join(cleanupDir, "config.yaml"), []byte("steps:\n"+step), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	h := NewCleanupConfigHandler(dir, logging.GetLoggerFromProfile("test")).(*CleanupConfigHandler)
	var calls []diskmaint.Options
	h.diskMaintenance = func(_ context.Context, opts diskmaint.Options) (*diskmaint.Report, error) {
		calls = append(calls, opts)
		return rep, nil
	}
	return h, &calls
}

func TestCleanupConfigHandler_DiskMaintenanceStepPassesParams(t *testing.T) {
	step := "  - type: disk_maintenance\n    dry_run: true\n    ignore_threshold: true\n    only: [caches, scratch]\n"
	h, calls := diskMaintenanceStepHandler(t, step, &diskmaint.Report{Level: 1})
	if err := h.Execute(t.Context(), &ScheduledJob{ID: "SCH-cleanup", JobType: JobTypeCleanup}); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if len(*calls) != 1 {
		t.Fatalf("disk maintenance ran %d times", len(*calls))
	}
	got := (*calls)[0]
	if !got.DryRun || !got.IgnoreThreshold || !slices.Equal(got.Only, []string{"caches", "scratch"}) || got.ProjectRoot != h.projectRoot {
		t.Fatalf("options = %+v", got)
	}
	if got.TaskStatus == nil || len(got.Config.Levels) == 0 {
		t.Fatal("step must pass the task lookup and the maintenance.disk config")
	}
}

func TestCleanupConfigHandler_DiskMaintenanceStepFailsWhenStillLowOrInterrupted(t *testing.T) {
	for _, tc := range []struct {
		name     string
		rep      *diskmaint.Report
		exitCode int
	}{
		{"still low", &diskmaint.Report{StillLow: true, Alert: "ALERT: free space low"}, diskmaint.LowSpaceExitCode},
		{"interrupted", &diskmaint.Report{Interrupted: "context deadline exceeded"}, 1},
	} {
		h, calls := diskMaintenanceStepHandler(t, "  - type: disk_maintenance\n", tc.rep)
		err := h.Execute(t.Context(), &ScheduledJob{ID: "SCH-cleanup", JobType: JobTypeCleanup})
		if err == nil || len(*calls) != 1 || rootruntime.ExitCodeFromError(err) != tc.exitCode {
			t.Fatalf("%s run must fail the step with exit code %d: %v", tc.name, tc.exitCode, err)
		}
	}
}

func TestCleanupConfigHandler_DiskMaintenanceStepRejectsUnknownOnly(t *testing.T) {
	h, calls := diskMaintenanceStepHandler(t, "  - type: disk_maintenance\n    only: [everything]\n", &diskmaint.Report{})
	if err := h.Execute(t.Context(), &ScheduledJob{ID: "SCH-cleanup", JobType: JobTypeCleanup}); err == nil || len(*calls) != 0 {
		t.Fatalf("unknown only value must fail before running: err=%v calls=%d", err, len(*calls))
	}
}
