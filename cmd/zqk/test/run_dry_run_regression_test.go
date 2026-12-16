package test

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testkit"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestRunCmd_DryRunMissingTestCaseReturnsError(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("ZQK_PROJECT_ROOT", tmpDir)

	store, err := storage.NewFileObjectStorageForTest(tmpDir)
	if err != nil {
		t.Fatalf("NewFileObjectStorageForTest: %v", err)
	}
	testkit.RegisterStorageTestCleanup(t, tmpDir, store)
	cli.RegisterStorageForProjectRoot(tmpDir, store)

	cmd := NewRunCmd()
	var stdout, stderr bytes.Buffer
	cmd.SetOut(&stdout)
	cmd.SetErr(&stderr)
	cmd.SetArgs([]string{"TST-NOPE", "--dry-run"})

	ctx := pkgctx.WithCommandOutputWriter(context.Background(), &stdout)
	cmd.SetContext(ctx)

	err = cmd.ExecuteContext(ctx)
	if err == nil {
		t.Fatalf("expected non-zero error for missing test case under --dry-run, got nil (stdout=%q stderr=%q)", stdout.String(), stderr.String())
	}
	if !strings.Contains(err.Error(), "1 test case(s) failed") {
		t.Errorf("expected '1 test case(s) failed' error, got: %v", err)
	}
}

func TestRunCmd_DryRunPrintsPlanNotPassAndDocumentsContract(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("ZQK_PROJECT_ROOT", tmpDir)

	store, err := storage.NewFileObjectStorageForTest(tmpDir)
	if err != nil {
		t.Fatalf("NewFileObjectStorageForTest: %v", err)
	}
	testkit.RegisterStorageTestCleanup(t, tmpDir, store)
	cli.RegisterStorageForProjectRoot(tmpDir, store)

	ctx := pkgctx.WithPromoteOnCreate(pkgctx.NewSystemContext())
	secCtx := pkgctx.NewSystemSecurityContext()

	scriptPath := filepath.Join(tmpDir, "probe.sh")
	if err := fileutil.WriteFile(scriptPath, []byte("#!/usr/bin/env bash\nexit 0\n"), 0o755); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	for _, id := range []string{"CRIT-DRY-CLI-1", "CRIT-DRY-CLI-2"} {
		if err := store.Create(ctx, secCtx, map[string]any{
			"id":             id,
			"kind":           "criteria",
			"schema_version": "2.0.0",
			"title":          "Dry run criterion " + id,
			"description":    "Verify dry-run CLI output",
			"status":         "originated",
			"category":       "acceptance",
		}); err != nil {
			t.Fatalf("create %s: %v", id, err)
		}
	}
	if err := store.Create(ctx, secCtx, map[string]any{
		"id":             "TST-DRY-CLI-1",
		"kind":           "test_case",
		"schema_version": "2.0.0",
		"title":          "Dry run CLI test case",
		"description":    "Dry run CLI test case",
		"status":         "active",
		"path_or_id":     scriptPath,
		"criteria_refs":  []string{"CRIT-DRY-CLI-1", "CRIT-DRY-CLI-2"},
	}); err != nil {
		t.Fatalf("create test_case: %v", err)
	}

	cmd := NewRunCmd()
	var stdout, stderr bytes.Buffer
	cmd.SetOut(&stdout)
	cmd.SetErr(&stderr)
	cmd.SetArgs([]string{"TST-DRY-CLI-1", "--dry-run"})

	runCtx := pkgctx.WithCommandOutputWriter(context.Background(), &stdout)
	cmd.SetContext(runCtx)
	if err := cmd.ExecuteContext(runCtx); err != nil {
		t.Fatalf("dry-run failed: %v (stderr=%q)", err, stderr.String())
	}

	out := stdout.String()
	if strings.Contains(out, "[PASS]") {
		t.Errorf("dry-run output must not contain [PASS], got:\n%s", out)
	}
	if strings.Contains(out, "1 passed, 0 failed") {
		t.Errorf("dry-run output must not report pass counts, got:\n%s", out)
	}
	if !strings.Contains(out, "[PLAN]") || !strings.Contains(out, "0 executed") {
		t.Errorf("expected dry-run output to show [PLAN] and '0 executed', got:\n%s", out)
	}
	if !strings.Contains(out, "CRIT-DRY-CLI-1 CRIT-DRY-CLI-2") {
		t.Errorf("expected dry-run batch plan to show combined criterion args, got:\n%s", out)
	}

	// Verify --help documents the script invocation contract.
	helpCmd := NewRunCmd()
	var helpOut bytes.Buffer
	helpCmd.SetOut(&helpOut)
	helpCmd.SetErr(&helpOut)
	helpCmd.SetArgs([]string{"--help"})
	_ = helpCmd.Execute()
	helpText := helpOut.String()
	for _, needle := range []string{"ZQK_TEST_BATCH=1", "ZQK_TEST_CRITERIA", "positional arguments", "--batch=false"} {
		if !strings.Contains(helpText, needle) {
			t.Errorf("expected test run --help to document %q, got:\n%s", needle, helpText)
		}
	}
}

func seedCriteriaFilterDryRunFixture(t *testing.T, tmpDir string) {
	t.Helper()
	store, err := storage.NewFileObjectStorageForTest(tmpDir)
	if err != nil {
		t.Fatalf("NewFileObjectStorageForTest: %v", err)
	}
	testkit.RegisterStorageTestCleanup(t, tmpDir, store)
	cli.RegisterStorageForProjectRoot(tmpDir, store)

	ctx := pkgctx.WithPromoteOnCreate(pkgctx.NewSystemContext())
	secCtx := pkgctx.NewSystemSecurityContext()

	scriptPath := filepath.Join(tmpDir, "probe_filter.sh")
	if err := fileutil.WriteFile(scriptPath, []byte("#!/usr/bin/env bash\nexit 0\n"), 0o755); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	for _, id := range []string{"CRIT-FLT-1", "CRIT-FLT-2", "CRIT-FLT-3"} {
		if err := store.Create(ctx, secCtx, map[string]any{
			"id":             id,
			"kind":           "criteria",
			"schema_version": "2.0.0",
			"title":          "Filter criterion " + id,
			"description":    "Filter criterion description",
			"status":         "originated",
			"category":       "acceptance",
		}); err != nil {
			t.Fatalf("create %s: %v", id, err)
		}
	}

	if err := store.Create(ctx, secCtx, map[string]any{
		"id":             "TST-FLT-MATCH",
		"kind":           "test_case",
		"schema_version": "2.0.0",
		"title":          "Matching test case",
		"description":    "Matching test case description",
		"status":         "active",
		"path_or_id":     scriptPath,
		"criteria_refs":  []string{"CRIT-FLT-1", "CRIT-FLT-2"},
	}); err != nil {
		t.Fatalf("create TST-FLT-MATCH: %v", err)
	}
	if err := store.Create(ctx, secCtx, map[string]any{
		"id":             "TST-FLT-OTHER",
		"kind":           "test_case",
		"schema_version": "2.0.0",
		"title":          "Unrelated test case",
		"description":    "Unrelated test case description",
		"status":         "active",
		"path_or_id":     scriptPath,
		"criteria_refs":  []string{"CRIT-FLT-3"},
	}); err != nil {
		t.Fatalf("create TST-FLT-OTHER: %v", err)
	}
}

func TestRunCmd_DryRunWithoutIDsAndCriteriaFlagVariants(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("ZQK_PROJECT_ROOT", tmpDir)
	seedCriteriaFilterDryRunFixture(t, tmpDir)

	// 1. Bare --dry-run without positional IDs plans all active test cases without error.
	cmd := NewRunCmd()
	var stdout, stderr bytes.Buffer
	cmd.SetOut(&stdout)
	cmd.SetErr(&stderr)
	cmd.SetArgs([]string{"--dry-run"})
	runCtx := pkgctx.WithCommandOutputWriter(context.Background(), &stdout)
	cmd.SetContext(runCtx)
	if err := cmd.ExecuteContext(runCtx); err != nil {
		t.Fatalf("bare --dry-run failed: %v (stderr=%q)", err, stderr.String())
	}
	out := stdout.String()
	if !strings.Contains(out, "TST-FLT-MATCH") || !strings.Contains(out, "TST-FLT-OTHER") {
		t.Fatalf("expected bare --dry-run to include both active test cases, got:\n%s", out)
	}

	// 2. --dry-run --criteria CRIT-FLT-1 (no positional IDs) filters out TST-FLT-OTHER and CRIT-FLT-2.
	stdout.Reset()
	stderr.Reset()
	cmd = NewRunCmd()
	cmd.SetOut(&stdout)
	cmd.SetErr(&stderr)
	cmd.SetArgs([]string{"--dry-run", "--criteria", "CRIT-FLT-1"})
	runCtx = pkgctx.WithCommandOutputWriter(context.Background(), &stdout)
	cmd.SetContext(runCtx)
	if err := cmd.ExecuteContext(runCtx); err != nil {
		t.Fatalf("--dry-run --criteria failed: %v (stderr=%q)", err, stderr.String())
	}
	out = stdout.String()
	if !strings.Contains(out, "TST-FLT-MATCH") || !strings.Contains(out, "CRIT-FLT-1") {
		t.Errorf("expected TST-FLT-MATCH and CRIT-FLT-1 in filtered dry-run, got:\n%s", out)
	}
	if strings.Contains(out, "TST-FLT-OTHER") || strings.Contains(out, "CRIT-FLT-2") {
		t.Errorf("expected TST-FLT-OTHER and CRIT-FLT-2 to be filtered out, got:\n%s", out)
	}

	// 3. --all --dry-run with comma-separated --criteria and repeated --criteria both work.
	for _, args := range [][]string{
		{"--all", "--dry-run", "--criteria", "CRIT-FLT-1,CRIT-FLT-2"},
		{"--all", "--dry-run", "--criteria", "CRIT-FLT-1", "--criteria", "CRIT-FLT-2"},
	} {
		stdout.Reset()
		stderr.Reset()
		cmd = NewRunCmd()
		cmd.SetOut(&stdout)
		cmd.SetErr(&stderr)
		cmd.SetArgs(args)
		runCtx = pkgctx.WithCommandOutputWriter(context.Background(), &stdout)
		cmd.SetContext(runCtx)
		if err := cmd.ExecuteContext(runCtx); err != nil {
			t.Fatalf("args %v failed: %v (stderr=%q)", args, err, stderr.String())
		}
		out = stdout.String()
		if !strings.Contains(out, "TST-FLT-MATCH") || !strings.Contains(out, "CRIT-FLT-1") || !strings.Contains(out, "CRIT-FLT-2") {
			t.Errorf("args %v expected TST-FLT-MATCH with CRIT-FLT-1 & CRIT-FLT-2, got:\n%s", args, out)
		}
		if strings.Contains(out, "TST-FLT-OTHER") {
			t.Errorf("args %v expected TST-FLT-OTHER to be filtered out, got:\n%s", args, out)
		}
	}

	// 4. --all --criteria with no matching test cases succeeds cleanly without running unrelated suites.
	stdout.Reset()
	stderr.Reset()
	cmd = NewRunCmd()
	cmd.SetOut(&stdout)
	cmd.SetErr(&stderr)
	cmd.SetArgs([]string{"--all", "--criteria", "CRIT-NO-MATCH"})
	runCtx = pkgctx.WithCommandOutputWriter(context.Background(), &stdout)
	cmd.SetContext(runCtx)
	if err := cmd.ExecuteContext(runCtx); err != nil {
		t.Fatalf("--all --criteria CRIT-NO-MATCH failed: %v (stderr=%q)", err, stderr.String())
	}
	if !strings.Contains(stdout.String(), "No active test cases matched the specified --criteria filter") {
		t.Errorf("expected no-match notice, got:\n%s", stdout.String())
	}

	// 5. Positional ID with mismatched --criteria prints explicit warning and fails closed on live run.
	stdout.Reset()
	stderr.Reset()
	cmd = NewRunCmd()
	cmd.SetOut(&stdout)
	cmd.SetErr(&stderr)
	cmd.SetArgs([]string{"TST-FLT-MATCH", "--criteria", "CRIT-FLT-3"})
	runCtx = pkgctx.WithCommandOutputWriter(context.Background(), &stdout)
	cmd.SetContext(runCtx)
	err := cmd.ExecuteContext(runCtx)
	if err == nil {
		t.Fatalf("expected explicit positional test_case with 0 matching criteria to fail closed on live run, got nil (stdout=%q)", stdout.String())
	}
	if !strings.Contains(stdout.String(), "has no criteria matching --criteria filter") {
		t.Errorf("expected explicit mismatch diagnostic, got:\n%s", stdout.String())
	}
}
