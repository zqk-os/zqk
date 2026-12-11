package test

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testkit"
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
