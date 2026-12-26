package scheduler

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func writeReleaseStateFile(t *testing.T, path, jobID, executionID, state string) {
	t.Helper()
	if err := fileutil.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	content := "job_id: " + jobID + "\nexecution_id: " + executionID + "\nstate: " + state + "\n"
	if err := fileutil.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func newReleaseTestRegistry(t *testing.T) (*JobStateRegistry, string) {
	t.Helper()
	reg := NewJobStateRegistry(t.TempDir()).(*JobStateRegistry)
	return reg, reg.StateDirForTest()
}

func TestReleaseCoverageExtraMigrateLegacyJobState(t *testing.T) {
	reg, stateDir := newReleaseTestRegistry(t)

	moved, err := reg.MigrateLegacyFlatStateFilesBestEffort()
	if err != nil || moved != 0 {
		t.Fatalf("missing state directory migration = %d, err %v", moved, err)
	}
	moved, err = reg.MigrateUnbucketedJobStateDirsBestEffort()
	if err != nil || moved != 0 {
		t.Fatalf("missing state directory bucket migration = %d, err %v", moved, err)
	}

	writeReleaseStateFile(t, filepath.Join(stateDir, "SCH-flat-exec-1.yaml"), "SCH-flat", "exec-1", "completed")
	writeReleaseStateFile(t, filepath.Join(stateDir, "invalid.yaml"), "", "", "")
	if err := fileutil.WriteFile(filepath.Join(stateDir, "broken.yaml"), []byte(":\n\t- ["), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(filepath.Join(stateDir, "notes.txt"), []byte("ignore"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(filepath.Join(stateDir, "_README.yaml"), []byte("purpose: hints\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	duplicateDest := reg.StateFilePathForJobExecutionForTest("SCH-dup", "exec-dup")
	writeReleaseStateFile(t, duplicateDest, "SCH-dup", "exec-dup", "completed")
	writeReleaseStateFile(t, filepath.Join(stateDir, "SCH-dup-exec-dup.yaml"), "SCH-dup", "exec-dup", "completed")

	moved, err = reg.MigrateLegacyFlatStateFilesBestEffort()
	if err != nil {
		t.Fatalf("flat migration: %v", err)
	}
	if moved != 2 {
		t.Fatalf("flat migration moved %d files, want 2", moved)
	}
	dest := reg.StateFilePathForJobExecutionForTest("SCH-flat", "exec-1")
	data, err := fileutil.ReadFile(dest)
	if err != nil || !strings.Contains(string(data), "job_id: SCH-flat") {
		t.Fatalf("migrated flat state = %q, err %v", data, err)
	}
	if fileutil.Exists(filepath.Join(stateDir, "SCH-flat-exec-1.yaml")) {
		t.Fatal("legacy flat state file remained after migration")
	}
	if fileutil.Exists(filepath.Join(stateDir, "SCH-dup-exec-dup.yaml")) {
		t.Fatal("duplicate flat state file remained after migration")
	}
	if !fileutil.Exists(filepath.Join(stateDir, "invalid.yaml")) {
		t.Fatal("state file without identifiers was moved")
	}

	moved, err = reg.MigrateLegacyFlatStateFilesBestEffort()
	if err != nil || moved != 0 {
		t.Fatalf("repeated flat migration = %d, err %v", moved, err)
	}
}

func TestReleaseCoverageExtraMigrateUnbucketedJobStateDirs(t *testing.T) {
	reg, stateDir := newReleaseTestRegistry(t)

	writeReleaseStateFile(t, filepath.Join(stateDir, "SCH-legacy", "exec-a.yaml"), "SCH-legacy", "exec-a", "completed")
	writeReleaseStateFile(t, filepath.Join(stateDir, "SCH-merge", "exec-new.yaml"), "SCH-merge", "exec-new", "failed")
	writeReleaseStateFile(t, filepath.Join(stateDir, "SCH-merge", "exec-same.yaml"), "SCH-merge", "exec-same", "completed")
	if err := fileutil.WriteFile(filepath.Join(stateDir, "SCH-merge", "notes.txt"), []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.MkdirAll(filepath.Join(stateDir, "empty-dir"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.MkdirAll(filepath.Join(stateDir, "locks"), 0o755); err != nil {
		t.Fatal(err)
	}

	mergeDest := filepath.Dir(reg.StateFilePathForJobExecutionForTest("SCH-merge", "exec-new"))
	writeReleaseStateFile(t, filepath.Join(mergeDest, "exec-same.yaml"), "SCH-merge", "exec-same", "in_progress")
	writeReleaseStateFile(t, filepath.Join(mergeDest, "exec-existing.yaml"), "SCH-merge", "exec-existing", "completed")

	moved, err := reg.MigrateUnbucketedJobStateDirsBestEffort()
	if err != nil {
		t.Fatalf("unbucketed migration: %v", err)
	}
	if moved < 2 {
		t.Fatalf("unbucketed migration moved %d entries", moved)
	}

	legacyDest := reg.StateFilePathForJobExecutionForTest("SCH-legacy", "exec-a")
	data, err := fileutil.ReadFile(legacyDest)
	if err != nil || !strings.Contains(string(data), "execution_id: exec-a") {
		t.Fatalf("migrated directory state = %q, err %v", data, err)
	}
	if fileutil.Exists(filepath.Join(stateDir, "SCH-legacy")) {
		t.Fatal("legacy job directory remained after bucket migration")
	}
	merged, err := fileutil.ReadFile(filepath.Join(mergeDest, "exec-new.yaml"))
	if err != nil || !strings.Contains(string(data), "execution_id: exec-a") || !strings.Contains(string(merged), "state: failed") {
		t.Fatalf("merged state = %q, err %v", merged, err)
	}
	same, err := fileutil.ReadFile(filepath.Join(mergeDest, "exec-same.yaml"))
	if err != nil || !strings.Contains(string(same), "state: in_progress") {
		t.Fatalf("existing destination state was replaced: %q, err %v", same, err)
	}
	if !fileutil.Exists(filepath.Join(stateDir, "empty-dir")) {
		t.Fatal("directory without a job id was migrated")
	}
	if !fileutil.Exists(filepath.Join(stateDir, "locks")) {
		t.Fatal("locks directory was migrated")
	}
	if id, err := readJobIDFromJobStateDir(filepath.Join(stateDir, "empty-dir")); err != nil || id != "" {
		t.Fatalf("empty directory job id = %q, err %v", id, err)
	}
	if _, err := readJobIDFromJobStateDir(filepath.Join(stateDir, "missing-dir")); err == nil {
		t.Fatal("missing directory returned a job id without error")
	}
	if err := reg.writeStateHintsFile(); err != nil {
		t.Fatalf("write state hints: %v", err)
	}
}

func TestReleaseCoverageExtraNotificationDisplayFormatting(t *testing.T) {
	previous := stdoutIsTerminal.Swap(true)
	t.Cleanup(func() { stdoutIsTerminal.Store(previous) })

	display := NewNotificationDisplay(nil).(*NotificationDisplay)
	cases := []JobNotification{
		{JobID: "SCH-1", JobType: "timer", Category: "maintenance", Event: notificationEventCompleted, Priority: PriorityLow, Title: "finished", Message: "done", Duration: 2 * time.Second, Timestamp: time.Now()},
		{JobID: "SCH-2", JobType: "event", Event: notificationEventFailed, Priority: PriorityHigh, Title: "failed", Error: errors.New("boom"), Timestamp: time.Now()},
		{JobID: "SCH-3", JobType: "manual", Event: notificationEventStatusUpdate, Priority: PriorityMedium, Title: "status", Timestamp: time.Now()},
		{JobID: "SCH-4", JobType: "manual", Event: "other", Priority: PriorityCritical, Title: "critical", Timestamp: time.Now()},
		{JobID: "SCH-5", JobType: "manual", Event: "other", Priority: "unknown", Title: "unknown priority", Timestamp: time.Now()},
	}
	for i := range cases {
		display.DisplayTerminalNotification(&cases[i])
	}
	if PriorityCritical.Level() <= PriorityHigh.Level() || !PriorityHigh.IsAtLeast(PriorityMedium) || PriorityLow.IsAtLeast(PriorityCritical) {
		t.Fatal("notification priority ordering is inconsistent")
	}
	if NotificationPriority("unknown").Level() != 1 {
		t.Fatal("unknown priority should use the lowest level")
	}

	stdoutIsTerminal.Store(false)
	display.DisplayTerminalNotification(&cases[0])
}
