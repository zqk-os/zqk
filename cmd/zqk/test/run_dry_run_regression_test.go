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
