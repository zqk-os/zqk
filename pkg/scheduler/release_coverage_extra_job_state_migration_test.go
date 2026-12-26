package scheduler

import (
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func writeStateFixture(t *testing.T, path, content string) {
	t.Helper()
	if err := fileutil.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("create state directory: %v", err)
	}
	if err := fileutil.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write state file: %v", err)
	}
}

func stateYAML(jobID, executionID string) string {
	return "job_id: " + jobID + "\nexecution_id: " + executionID + "\nstate: completed\n"
}

func TestReleaseCoverageExtraJobStateMigration(t *testing.T) {
	root := t.TempDir()
	registry := NewJobStateRegistry(root).(*JobStateRegistry)
	stateDir := filepath.Join(root, paths.ProjectDataDir, paths.SchedulerDir, paths.StateDir)

	if moved, err := registry.MigrateLegacyFlatStateFilesBestEffort(); err != nil || moved != 0 {
		t.Fatalf("migration of missing state directory = %d, %v", moved, err)
	}
	if moved, err := registry.MigrateUnbucketedJobStateDirsBestEffort(); err != nil || moved != 0 {
		t.Fatalf("directory migration of missing state directory = %d, %v", moved, err)
	}

	writeStateFixture(t, filepath.Join(stateDir, "flat-one.yaml"), stateYAML("SCH-flat-one", "EXE-flat-one"))
	writeStateFixture(t, filepath.Join(stateDir, "invalid.yaml"), ":\n  - invalid: [\n")
	writeStateFixture(t, filepath.Join(stateDir, "notes.txt"), "ignored")
	writeStateFixture(t, filepath.Join(stateDir, "missing-ids.yaml"), "state: completed\n")

	duplicateDest := registry.stateFilePathForJobExecution("SCH-flat-dup", "EXE-flat-dup")
	writeStateFixture(t, duplicateDest, stateYAML("SCH-flat-dup", "EXE-flat-dup"))
	writeStateFixture(t, filepath.Join(stateDir, "flat-dup.yaml"), stateYAML("SCH-flat-dup", "EXE-flat-dup"))

	moved, err := registry.MigrateLegacyFlatStateFilesBestEffort()
	if err != nil {
		t.Fatalf("flat migration: %v", err)
	}
	if moved < 2 {
		t.Fatalf("flat migration moved %d files, want at least 2", moved)
	}
	if _, err := fileutil.Stat(filepath.Join(stateDir, "flat-one.yaml")); err == nil {
		t.Fatal("legacy flat state file was not moved")
	}
	if _, err := fileutil.Stat(registry.stateFilePathForJobExecution("SCH-flat-one", "EXE-flat-one")); err != nil {
		t.Fatalf("migrated flat state file missing: %v", err)
	}
	if _, err := fileutil.Stat(filepath.Join(stateDir, "flat-dup.yaml")); err == nil {
		t.Fatal("duplicate flat state file was not removed")
	}

	writeStateFixture(t, filepath.Join(stateDir, "SCH-legacy-dir", "EXE-1.yaml"), stateYAML("SCH-legacy-dir", "EXE-1"))
	writeStateFixture(t, filepath.Join(stateDir, "SCH-legacy-dir", "readme.txt"), "ignored")
	writeStateFixture(t, filepath.Join(stateDir, "empty-dir", "readme.txt"), "no job id")
	writeStateFixture(t, filepath.Join(stateDir, "locks", "lock.yaml"), stateYAML("SCH-lock", "EXE-lock"))

	mergeJob := "SCH-legacy-merge"
	mergeDest := filepath.Join(stateDir, schedulerStateBucket(mergeJob), sanitizeJobIDForPathSegment(mergeJob))
	writeStateFixture(t, filepath.Join(mergeDest, "EXE-existing.yaml"), stateYAML(mergeJob, "EXE-existing"))
	writeStateFixture(t, filepath.Join(mergeDest, "EXE-dup.yaml"), stateYAML(mergeJob, "EXE-dup"))
	writeStateFixture(t, filepath.Join(stateDir, mergeJob, "EXE-new.yaml"), stateYAML(mergeJob, "EXE-new"))
	writeStateFixture(t, filepath.Join(stateDir, mergeJob, "EXE-dup.yaml"), stateYAML(mergeJob, "EXE-dup"))

	moved, err = registry.MigrateUnbucketedJobStateDirsBestEffort()
	if err != nil {
		t.Fatalf("directory migration: %v", err)
	}
	if moved == 0 {
		t.Fatal("directory migration moved nothing")
	}
	legacyDest := filepath.Join(stateDir, schedulerStateBucket("SCH-legacy-dir"), sanitizeJobIDForPathSegment("SCH-legacy-dir"), "EXE-1.yaml")
	if _, err := fileutil.Stat(legacyDest); err != nil {
		t.Fatalf("legacy job directory was not moved to %s: %v", legacyDest, err)
	}
	if _, err := fileutil.Stat(filepath.Join(mergeDest, "EXE-new.yaml")); err != nil {
		t.Fatalf("merged state file missing: %v", err)
	}
	if _, err := fileutil.Stat(filepath.Join(stateDir, mergeJob)); err == nil {
		t.Fatal("merged source directory still exists")
	}

	jobID, err := registry.readJobIDFromJobStateDir(filepath.Dir(legacyDest))
	if err != nil || jobID != "SCH-legacy-dir" {
		t.Fatalf("job id from migrated directory = %q, %v", jobID, err)
	}
	jobID, err = readJobIDFromJobStateDir(filepath.Dir(legacyDest))
	if err != nil || jobID != "SCH-legacy-dir" {
		t.Fatalf("package job id lookup = %q, %v", jobID, err)
	}
	if jobID, err := readJobIDFromJobStateDir(filepath.Join(stateDir, "empty-dir")); err != nil || jobID != "" {
		t.Fatalf("directory without job id = %q, %v", jobID, err)
	}
	if _, err := readJobIDFromJobStateDir(filepath.Join(stateDir, "absent")); err == nil {
		t.Fatal("missing directory lookup succeeded")
	}
	if _, err := registry.readJobIDFromJobStateDir(filepath.Join(stateDir, "absent")); err == nil {
		t.Fatal("missing registry directory lookup succeeded")
	}
}
