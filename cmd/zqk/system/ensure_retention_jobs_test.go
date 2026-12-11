package system

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/bootstrap"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestNewEnsureRetentionJobsCmd(t *testing.T) {
	t.Parallel()
	cmd := NewEnsureRetentionJobsCmd()
	if cmd == nil {
		t.Fatal("NewEnsureRetentionJobsCmd() returned nil")
	}
	if cmd.Use != "ensure-retention-jobs" {
		t.Errorf("expected Use \"ensure-retention-jobs\", got %q", cmd.Use)
	}
	if cmd.Short == emptyValue {
		t.Error("command should have a short description")
	}
}

func TestEnsureRetentionJobsCommandHasRunE(t *testing.T) {
	t.Parallel()
	cmd := NewEnsureRetentionJobsCmd()
	if cmd.RunE == nil {
		t.Error("ensure-retention-jobs command should have RunE")
	}
}

func TestEnsureRetentionJobsInProject_EmptyRoot(t *testing.T) {
	t.Parallel()
	logger := logging.GetLoggerFromProfile("test")
	result, err := EnsureRetentionJobsInProject("", logger, nil)
	if err == nil {
		t.Error("expected error when project root is empty")
	}
	if result != nil {
		t.Error("expected nil result when project root is empty")
	}
}

// TestEnsureRetentionJobsResult_HasCachePrewarmAndAutofixFields ensures the result struct
// includes cache_prewarm and autofix_batch_cleanup fields for JSON/YAML output.
func TestEnsureRetentionJobsResult_HasCachePrewarmAndAutofixFields(t *testing.T) {
	t.Parallel()
	r := &EnsureRetentionJobsResult{
		CachePrewarmJobCreated:        true,
		AutofixBatchCleanupJobCreated: true,
	}
	if !r.CachePrewarmJobCreated || !r.AutofixBatchCleanupJobCreated {
		t.Error("EnsureRetentionJobsResult must include CachePrewarmJobCreated and AutofixBatchCleanupJobCreated")
	}
}

func TestParseTemplateScheduleAndEnv(t *testing.T) {
	t.Parallel()
	y := `
schedule_expression: "0 */4 * * *"
environment_variables:
  FOO: "bar"
`
	sched, env, hasEnv, err := parseTemplateScheduleAndEnv([]byte(y))
	if err != nil {
		t.Fatal(err)
	}
	if sched != "0 */4 * * *" {
		t.Errorf("schedule: got %q", sched)
	}
	if !hasEnv || env == nil || env["FOO"] != "bar" {
		t.Errorf("env: %+v hasEnv=%v", env, hasEnv)
	}
	sched2, _, hasEnv2, err := parseTemplateScheduleAndEnv([]byte(`schedule_expression: "x"`))
	if err != nil {
		t.Fatal(err)
	}
	if sched2 != "x" || hasEnv2 {
		t.Errorf("no env: sched=%q hasEnv=%v", sched2, hasEnv2)
	}
}

func TestEnsureRetentionJobs_FallbackToEmbeddedTemplates(t *testing.T) {
	t.Parallel()
	tmp := t.TempDir()
	testkit.RegisterTempProjectTeardown(t, tmp, nil)
	logger := logging.GetLoggerFromProfile("test")

	// Extract bootstrap specs into tmp, but do not extract scripts/
	if err := bootstrap.ExtractTo(tmp, logger, true); err != nil {
		t.Fatalf("ExtractTo failed: %v", err)
	}

	// Deliberately remove scripts/ if it was extracted, simulating a binary user's standalone project
	_ = fileutil.RemoveAll(filepath.Join(tmp, "scripts"))
	_ = fileutil.EnsureDir(filepath.Join(tmp, paths.ProcessDir))

	result, err := EnsureRetentionJobsInProject(tmp, logger, nil)
	if err != nil {
		t.Fatalf("EnsureRetentionJobsInProject failed: %v", err)
	}
	if result == nil {
		t.Fatal("expected non-nil result")
	}
	if len(result.CreatedJobIDs) == 0 {
		t.Fatal("expected jobs to be created via embedded bootstrap archive templates")
	}
	if len(result.MissingRequiredJobIDs) != 0 {
		t.Fatalf("expected all required jobs to be created from embedded templates, missing: %v", result.MissingRequiredJobIDs)
	}
	hasCapOrch := false
	for _, id := range result.CreatedJobIDs {
		if id == "SCH-cap-orchestrator" {
			hasCapOrch = true
			break
		}
	}
	if !hasCapOrch {
		t.Fatalf("expected SCH-cap-orchestrator to be created from embedded archive, created=%v", result.CreatedJobIDs)
	}

	// Regression: freshly seeded built-in scheduler jobs must not be reported outdated by
	// SyncSeededSchedulerJobs due to trailing newline differences from YAML block scalars.
	syncRes, err := SyncSeededSchedulerJobs(tmp, true)
	if err != nil {
		t.Fatalf("SyncSeededSchedulerJobs dry-run failed: %v", err)
	}
	if len(syncRes.Outdated) != 0 {
		t.Fatalf("expected 0 outdated built-in scheduler jobs immediately after seeding, got %v", syncRes.Outdated)
	}
}

func TestCommandArgsEqual_IgnoresTrailingNewline(t *testing.T) {
	stored := []string{"-c", "set -e\nZQK=\"${ZQK_BIN:-zqk}\"\n\"$ZQK\" system check all --auto-fix"}
	tmpl := []string{"-c", "set -e\nZQK=\"${ZQK_BIN:-zqk}\"\n\"$ZQK\" system check all --auto-fix\n"}
	if !commandArgsEqual(stored, tmpl) {
		t.Fatal("expected commandArgsEqual to ignore trailing newline difference")
	}
	different := []string{"-c", "set -e\nZQK=\"${ZQK_BIN:-zqk}\"\n\"$ZQK\" system check all --auto-fix --auto-remedy\n"}
	if commandArgsEqual(stored, different) {
		t.Fatal("expected commandArgsEqual to detect flag differences")
	}
}

// TestEnsureRetentionJobs_MissingRequiredTemplateNotSatisfied_Issue2713 verifies that
// when a required_jobs entry references a missing template file, ensure-retention-jobs
// records it in MissingRequiredJobIDs, sets AlreadySatisfied=false, and never reports
// "already satisfied" / "present".
func TestEnsureRetentionJobs_MissingRequiredTemplateNotSatisfied_Issue2713(t *testing.T) {
	t.Parallel()
	tmp := t.TempDir()
	testkit.RegisterTempProjectTeardown(t, tmp, nil)
	logger := logging.GetLoggerFromProfile("test")

	if err := bootstrap.ExtractTo(tmp, logger, true); err != nil {
		t.Fatalf("ExtractTo failed: %v", err)
	}
	_ = fileutil.EnsureDir(filepath.Join(tmp, paths.ProcessDir))

	// Override scheduler_maintenance_config.yaml with a required job whose template does not exist
	// on disk or in the embedded archive.
	cfgPath := filepath.Join(tmp, ".zqk", "specs", "configs", "scheduler_maintenance_config.yaml")
	customCfg := `required_jobs:
  - id: SCH-missing-template-test
    job_type: maintenance
    template_file: scripts/scheduler_jobs/does_not_exist_2713.yaml
`
	if err := fileutil.WriteFile(cfgPath, []byte(customCfg), paths.FilePerm644); err != nil {
		t.Fatalf("write custom scheduler_maintenance_config.yaml: %v", err)
	}

	result, err := EnsureRetentionJobsInProject(tmp, logger, nil)
	if err != nil {
		t.Fatalf("EnsureRetentionJobsInProject returned unexpected error: %v", err)
	}
	if result.AlreadySatisfied {
		t.Fatalf("expected AlreadySatisfied=false when required job template is missing; message=%q", result.Message)
	}
	if len(result.MissingRequiredJobIDs) != 1 || result.MissingRequiredJobIDs[0] != "SCH-missing-template-test" {
		t.Fatalf("expected MissingRequiredJobIDs=[SCH-missing-template-test], got %v", result.MissingRequiredJobIDs)
	}
	if strings.Contains(strings.ToLower(result.Message), "already satisfied") {
		t.Fatalf("message must not claim already satisfied when a required job is missing: %q", result.Message)
	}
	if !strings.Contains(result.Message, "SCH-missing-template-test") {
		t.Fatalf("message should mention missing required job ID: %q", result.Message)
	}
}
