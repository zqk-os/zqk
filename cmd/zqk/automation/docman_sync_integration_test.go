package automation

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/zqk-os/zqk/pkg/execwrap"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/testkit"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

var (
	docmanSyncBinOnce sync.Once
	docmanSyncBinDir  string
	docmanSyncBinPath string
	docmanSyncBinErr  error
)

func TestMain(m *testing.M) {
	code := m.Run()
	if docmanSyncBinDir != "" {
		if err := fileutil.RemoveAll(docmanSyncBinDir); err != nil {
			panic("cleanup docman sync test binary dir: " + err.Error())
		}
	}
	os.Exit(code)
}

func setupDocmanSyncIntegrationRoot(t *testing.T, kind, docName, content string) (string, string) {
	t.Helper()
	t.Setenv(zqkenv.TestAllowCASFallthrough().Name(), "1")

	oldDir, err := fileutil.Getwd()
	if err != nil {
		t.Fatalf("failed to get current directory: %v", err)
	}

	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            kind,
		SeedSchemaPlane: true,
		SkipFileStorage: true,
	})
	projectRoot := proj.Root

	docsDir := filepath.Join(projectRoot, "docs", "test")
	if err := fileutil.MkdirAll(docsDir, paths.DirPerm755); err != nil {
		t.Fatalf("failed to create docs dir: %v", err)
	}

	testDoc := filepath.Join(docsDir, docName)
	if err := fileutil.WriteSecureFile(testDoc, []byte(content)); err != nil {
		t.Fatalf("failed to create test doc: %v", err)
	}

	t.Cleanup(func() {
		if chdirErr := fileutil.Chdir(oldDir); chdirErr != nil {
			t.Errorf("restore working directory %s: %v", oldDir, chdirErr)
		}
	})
	if err := fileutil.Chdir(projectRoot); err != nil {
		t.Fatalf("failed to change to project root: %v", err)
	}

	cliBin := getDocmanSyncTestBinary(t, oldDir)
	return projectRoot, cliBin
}

func getDocmanSyncTestBinary(t *testing.T, buildDir string) string {
	t.Helper()
	if envBin := zqkenv.TestCLIBinary().Get(); envBin != "" {
		if _, err := fileutil.Stat(envBin); err == nil {
			return envBin
		}
	}
	docmanSyncBinOnce.Do(func() {
		tmpDir, err := fileutil.MkdirTemp("", "zqk-docman-sync-bin-*")
		if err != nil {
			docmanSyncBinErr = err
			return
		}
		docmanSyncBinDir = tmpDir
		binPath := filepath.Join(tmpDir, paths.CLICommandName)
		cmd := execwrap.Command("go", "build", "-o", binPath, "github.com/zqk-os/zqk/cmd/zqk")
		cmd.Dir = buildDir
		if output, err := cmd.CombinedOutput(); err != nil {
			docmanSyncBinErr = fmt.Errorf("%w\nOutput: %s", err, output)
			return
		}
		docmanSyncBinPath = binPath
	})
	if docmanSyncBinErr != nil {
		t.Fatalf("failed to build %s test binary: %v", paths.CLICommandName, docmanSyncBinErr)
	}
	return docmanSyncBinPath
}

// TestDocmanSyncCmd_Integration tests the actual command execution
func TestDocmanSyncCmd_Integration(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}

	projectRoot, cliBin := setupDocmanSyncIntegrationRoot(
		t,
		"cmd.automation.docman_sync_integration",
		"integration-test.md",
		"# Integration Test Document\n\n## Overview\n\nThis is a test document for integration testing of docman-sync command.\n",
	)

	cmd := execwrap.Command(cliBin, "automation", "docman-sync", "--context", automationProfileAIAgent)
	zqkenv.WireExecForIsolatedProject(cmd, projectRoot)
	cmd.Env = testkit.SubprocessEnvWithHarnessKey(projectRoot)
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("command failed: %v\nOutput: %s", err, output)
	}

	outputStr := string(output)
	if !strings.Contains(outputStr, "Created") && !strings.Contains(outputStr, "Skipped") {
		t.Errorf("expected output to contain 'Created' or 'Skipped', got: %s", outputStr)
	}
}

// TestDocmanSyncCmd_DryRun tests the dry-run mode
func TestDocmanSyncCmd_DryRun(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}

	projectRoot, cliBin := setupDocmanSyncIntegrationRoot(
		t,
		"cmd.automation.docman_sync_dry_run",
		"dry-run-test.md",
		"# Dry Run Test Document\n\n## Overview\n\nThis is a test document for dry-run testing.\n",
	)

	cmd := execwrap.Command(cliBin, "automation", "docman-sync", "--dry-run", "--context", automationProfileAIAgent)
	zqkenv.WireExecForIsolatedProject(cmd, projectRoot)
	cmd.Env = testkit.SubprocessEnvWithHarnessKey(projectRoot)
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("command failed: %v\nOutput: %s", err, output)
	}

	outputStr := string(output)
	if !strings.Contains(outputStr, "Would create") {
		t.Errorf("expected output to contain 'Would create', got: %s", outputStr)
	}
}

// TestDocmanSyncCmd_CheckOnly tests the check-only mode
func TestDocmanSyncCmd_CheckOnly(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}

	projectRoot, cliBin := setupDocmanSyncIntegrationRoot(
		t,
		"cmd.automation.docman_sync_check_only",
		"check-only-test.md",
		"# Check Only Test Document\n\n## Overview\n\nThis is a test document for check-only testing.\n",
	)

	cmd := execwrap.Command(cliBin, "automation", "docman-sync", "--check-only", "--context", automationProfileAIAgent)
	zqkenv.WireExecForIsolatedProject(cmd, projectRoot)
	cmd.Env = testkit.SubprocessEnvWithHarnessKey(projectRoot)
	output, err := cmd.CombinedOutput()

	if err == nil {
		t.Fatalf("expected command to exit with error code 1 when registration is needed; output: %s", output)
	}

	if exitError, ok := err.(*exec.ExitError); ok {
		if exitError.ExitCode() != 1 {
			t.Errorf("expected exit code 1, got %d\nOutput: %s", exitError.ExitCode(), output)
		}
	} else {
		t.Errorf("expected ExitError, got %v\nOutput: %s", err, output)
	}
	if !strings.Contains(string(output), "registration needed") {
		t.Errorf("expected output to report registration needed, got: %s", output)
	}
}
