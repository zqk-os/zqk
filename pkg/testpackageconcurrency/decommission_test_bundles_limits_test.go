package testpackageconcurrency

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func writeLimitsFixture(t *testing.T, path string, limits map[string]int) {
	t.Helper()
	if err := fileutil.MkdirAll(filepath.Dir(path), paths.DirPerm755); err != nil {
		t.Fatalf("MkdirAll %s: %v", filepath.Dir(path), err)
	}
	raw, err := json.Marshal(limitsFile{SchemaVersion: 1, MaxConcurrentJobsByPackage: limits})
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	if err := fileutil.WriteFile(path, raw, paths.FilePerm600); err != nil {
		t.Fatalf("WriteFile %s: %v", path, err)
	}
}

func TestLimitsStatePath_FilePathsUseStateAndLegacyDirs(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	wantNew := filepath.Join(root, paths.ProjectDataDir, paths.StateDir, "test_package_concurrency_limits.json")
	if got := LimitsFilePath(root); got != wantNew {
		t.Fatalf("LimitsFilePath = %q, want %q", got, wantNew)
	}
	wantLegacy := filepath.Join(root, paths.ProjectDataDir, paths.TestBundlesDir, "package_concurrency_limits.json")
	if got := LegacyLimitsFilePath(root); got != wantLegacy {
		t.Fatalf("LegacyLimitsFilePath = %q, want %q", got, wantLegacy)
	}
}

func TestLimitsStatePath_NewPathWinsOverLegacy(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	writeLimitsFixture(t, LimitsFilePath(root), map[string]int{"./pkg/storage": 3})
	writeLimitsFixture(t, LegacyLimitsFilePath(root), map[string]int{"pkg/storage": 1, "pkg/legacy": 5})

	got, err := ReadLimitsMap(root)
	if err != nil {
		t.Fatalf("ReadLimitsMap: %v", err)
	}
	if len(got) != 1 || got["pkg/storage"] != 3 {
		t.Fatalf("expected only new-path limits {pkg/storage:3}, got %v", got)
	}
}

func TestLimitsStatePath_LegacyFallbackWhenNewMissing(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	writeLimitsFixture(t, LegacyLimitsFilePath(root), map[string]int{"./pkg/legacy": 5, "pkg/huge": 99})

	got, err := ReadLimitsMap(root)
	if err != nil {
		t.Fatalf("ReadLimitsMap: %v", err)
	}
	if len(got) != 2 || got["pkg/legacy"] != 5 || got["pkg/huge"] != 32 {
		t.Fatalf("expected legacy limits {pkg/legacy:5 pkg/huge:32}, got %v", got)
	}
}

func TestLimitsStatePath_BothMissingReturnsNil(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	if err := fileutil.MkdirAll(filepath.Dir(LimitsFilePath(root)), paths.DirPerm755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	got, err := ReadLimitsMap(root)
	if err != nil {
		t.Fatalf("ReadLimitsMap: %v", err)
	}
	if got != nil {
		t.Fatalf("expected nil map when both files are missing, got %v", got)
	}
}

func TestLimitsStatePath_CorruptNewFileDoesNotFallBack(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	newPath := LimitsFilePath(root)
	writeLimitsFixture(t, LegacyLimitsFilePath(root), map[string]int{"pkg/legacy": 5})
	if err := fileutil.MkdirAll(filepath.Dir(newPath), paths.DirPerm755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := fileutil.WriteFile(newPath, []byte(`{"max_concurrent_jobs_by_package":`), paths.FilePerm600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	got, err := ReadLimitsMap(root)
	if err == nil {
		t.Fatalf("expected parse error for corrupt new-path file, got limits %v", got)
	}
	if !strings.Contains(err.Error(), newPath) {
		t.Fatalf("expected error to name %s, got: %v", newPath, err)
	}
}
