package storage_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// TestFailClosedGate_TestsMayNotWriteRepoProcessState verifies that tests cannot mutate
// repository-root process state (BLI-CEF-R13-NO-REPO-WRITE-GATE-001).
func TestFailClosedGate_TestsMayNotWriteRepoProcessState(t *testing.T) {
	home, err := fileutil.UserHomeDir()
	if err != nil {
		t.Fatalf("UserHomeDir: %v", err)
	}
	// Must not live under $TMPDIR or contain "-test-", or IsTestOrTempProjectRoot
	// treats it as an isolated test root and the gate no-ops.
	probe := filepath.Join(home, "Library", "Caches", "zqk-r13-repo-write-guard-probe")
	if err := paths.EnsureProcessAndObjectSpecsLayout(probe); err != nil {
		t.Fatalf("EnsureProcessAndObjectSpecsLayout probe: %v", err)
	}
	t.Cleanup(func() { _ = fileutil.RemoveAll(probe) })

	sp, err := storage.NewFileObjectStorage(probe)
	if err != nil {
		t.Fatalf("NewFileObjectStorage probe: %v", err)
	}
	err = sp.CheckTestRepoWriteGuard()
	if err == nil {
		t.Fatal("expected Create-equivalent guard to fail closed on a non-temp repo root")
	}
	if !strings.Contains(err.Error(), "fail-closed gate: tests may not write to repository root process state") {
		t.Fatalf("expected fail-closed gate error message, got: %v", err)
	}

	tempRoot := t.TempDir()
	spTemp, err := storage.NewFileObjectStorageForTest(tempRoot)
	if err != nil {
		t.Fatalf("NewFileObjectStorageForTest: %v", err)
	}
	if guardErr := spTemp.CheckTestRepoWriteGuard(); guardErr != nil {
		t.Fatalf("CheckTestRepoWriteGuard should pass for temp directory, got: %v", guardErr)
	}

	if evalTemp, err := filepath.EvalSymlinks(tempRoot); err == nil {
		spEval, err := storage.NewFileObjectStorageForTest(evalTemp)
		if err != nil {
			t.Fatalf("NewFileObjectStorageForTest eval: %v", err)
		}
		if guardErr := spEval.CheckTestRepoWriteGuard(); guardErr != nil {
			t.Fatalf("CheckTestRepoWriteGuard should pass for symlink-resolved temp directory (%s), got: %v", evalTemp, guardErr)
		}
	}
}
