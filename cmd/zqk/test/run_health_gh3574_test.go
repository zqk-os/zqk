package test

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	schedpkg "github.com/zqk-os/zqk/pkg/scheduler"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testkit"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/validation/qa"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

// seedGH3574TestCase creates one criterion and one active test_case whose script exits with exitCode.
func seedGH3574TestCase(t *testing.T, store storage.ObjectStorageProvider, root, tcID string, exitCode int) {
	t.Helper()
	ctx := pkgctx.WithPromoteOnCreate(pkgctx.NewSystemContext())
	secCtx := pkgctx.NewSystemSecurityContext()
	script := filepath.Join(root, tcID+".sh")
	body := "#!/usr/bin/env bash\nexit 0\n"
	if exitCode != 0 {
		body = "#!/usr/bin/env bash\nexit 1\n"
	}
	if err := fileutil.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatalf("write script: %v", err)
	}
	critID := "CRIT-" + tcID
	if err := store.Create(ctx, secCtx, map[string]any{
		"id": critID, "kind": "criteria", "schema_version": "2.0.0",
		"title": "Criterion for " + tcID, "description": "GH-3574 health line criterion",
		"status": "originated", "category": "acceptance",
	}); err != nil {
		t.Fatalf("create %s: %v", critID, err)
	}
	if err := store.Create(ctx, secCtx, map[string]any{
		"id": tcID, "kind": "test_case", "schema_version": "2.0.0",
		"title": "GH-3574 test case " + tcID, "description": "GH-3574 health line test case",
		"status": "active", "path_or_id": script, "criteria_refs": []string{critID},
	}); err != nil {
		t.Fatalf("create %s: %v", tcID, err)
	}
}

func newGH3574Project(t *testing.T) (string, storage.ObjectStorageProvider) {
	t.Helper()
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{SeedSchemaPlane: true})
	t.Setenv(zqkenv.ProjectRoot().Name(), proj.Root)
	cli.RegisterStorageForProjectRoot(proj.Root, proj.FileStorage)
	t.Cleanup(func() { cli.UnregisterStorageForProjectRoot(proj.Root) })
	return proj.Root, proj.FileStorage
}

func runGH3574TestRun(t *testing.T, args ...string) error {
	t.Helper()
	cmd := NewRunCmd()
	var stdout, stderr bytes.Buffer
	cmd.SetOut(&stdout)
	cmd.SetErr(&stderr)
	cmd.SetArgs(args)
	ctx := pkgctx.WithCommandOutputWriter(context.Background(), &stdout)
	cmd.SetContext(ctx)
	return cmd.ExecuteContext(ctx)
}

func readGH3574HealthLines(t *testing.T, root string) []map[string]any {
	t.Helper()
	lines, err := schedpkg.ReadTestBundleHealthTailLines(context.Background(), root, 500)
	if err != nil {
		t.Fatalf("expected zqk test run to write %s: %v", schedpkg.TestBundlesHealthFilePath(root), err)
	}
	return lines
}

// TestRunCmd_RecordsHealthLinesForConvergenceMeasure_GH3574 reproduces GH-3574: `zqk test run` wrote no
// test-bundles/health.jsonl line, so `zqk convergence measure` saw an empty window after running tests.
func TestRunCmd_RecordsHealthLinesForConvergenceMeasure_GH3574(t *testing.T) {
	root, store := newGH3574Project(t)
	seedGH3574TestCase(t, store, root, "TST-GH3574-PASS", 0)
	seedGH3574TestCase(t, store, root, "TST-GH3574-FAIL", 1)

	if err := runGH3574TestRun(t, "TST-GH3574-PASS", "--dry-run"); err != nil {
		t.Fatalf("dry-run: %v", err)
	}
	if _, err := fileutil.Stat(schedpkg.TestBundlesHealthFilePath(root)); err == nil {
		t.Fatalf("--dry-run must not record health lines")
	}

	if err := runGH3574TestRun(t, "TST-GH3574-PASS"); err != nil {
		t.Fatalf("passing test run: %v", err)
	}
	lines := readGH3574HealthLines(t, root)
	if len(lines) != 1 {
		t.Fatalf("expected 1 health line after one executed test case, got %d: %#v", len(lines), lines)
	}
	passLine := lines[0]
	wantFP := schedpkg.FingerprintBundleCommand("zqk test run TST-GH3574-PASS")
	if got := objects.GetString(passLine, schedpkg.KeyBundleCommandFingerprint); got != wantFP {
		t.Errorf("fingerprint = %q, want %q", got, wantFP)
	}
	if got := objects.GetString(passLine, schedpkg.KeyTestOutcome); got != "pass" {
		t.Errorf("test_outcome = %q, want pass", got)
	}
	if got := objects.GetString(passLine, "source"); got != "zqk_test_run" {
		t.Errorf("source = %q, want zqk_test_run", got)
	}

	snap := schedpkg.BuildTestBundleConvergenceSnapshot(root, lines)
	if snap.LinesInWindow != 1 || snap.DeltaAssessment != "neutral" || !snap.ReadyForSessionCompletion {
		t.Fatalf("measure over test-run lines: lines=%d delta=%q ready=%v blocked=%v",
			snap.LinesInWindow, snap.DeltaAssessment, snap.ReadyForSessionCompletion, snap.SessionCompletionBlockedReasons)
	}

	if err := runGH3574TestRun(t, "TST-GH3574-FAIL"); err == nil {
		t.Fatalf("failing test case must exit non-zero")
	}
	lines = readGH3574HealthLines(t, root)
	if len(lines) != 2 {
		t.Fatalf("expected 2 health lines, got %d", len(lines))
	}
	failLine := lines[1]
	if got := objects.GetString(failLine, schedpkg.KeyTestOutcome); got != "test_fail" {
		t.Errorf("failing test_outcome = %q, want test_fail", got)
	}
	snap = schedpkg.BuildTestBundleConvergenceSnapshot(root, lines)
	if snap.ReadyForSessionCompletion || len(snap.FailingFingerprintsNow) != 1 {
		t.Fatalf("failing test case must block readiness: ready=%v failing=%v", snap.ReadyForSessionCompletion, snap.FailingFingerprintsNow)
	}
	failFP := schedpkg.FingerprintBundleCommand("zqk test run TST-GH3574-FAIL")
	if rerun := snap.SuggestedRerunByFingerprint[failFP]; len(rerun) != 1 || rerun[0] != "zqk test run TST-GH3574-FAIL" {
		t.Errorf("suggested rerun = %v, want [zqk test run TST-GH3574-FAIL]", rerun)
	}
}

func TestRunHealthGH3574TouchedFiles_ASTAuditorZeroViolations(t *testing.T) {
	t.Parallel()
	auditor := qa.NewASTAuditor()
	for _, file := range []string{"run.go", "run_health.go", "run_health_gh3574_test.go"} {
		violations, err := auditor.AuditFile(file)
		if err != nil {
			t.Fatalf("AuditFile(%s): %v", file, err)
		}
		for _, v := range violations {
			sev := strings.ToLower(v.Severity)
			if sev == "high" || sev == "medium" || sev == "error" {
				t.Errorf("ASTAuditor violation in %s:%d [%s/%s]: %s", file, v.Pos.Line, v.Severity, v.Type, v.Message)
			}
		}
	}
}
