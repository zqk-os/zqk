package system

import (
	"path/filepath"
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
