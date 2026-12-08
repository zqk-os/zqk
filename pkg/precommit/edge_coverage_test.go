package precommit

import (
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestPrecommitEdgeErrorPaths(t *testing.T) {
	// Case 1: .zqk is a regular file, causing MkdirAll and ReadDir non-NotExist errors.
	rootWithFile := t.TempDir()
	zqkFile := filepath.Join(rootWithFile, paths.ProjectDataDir)
	if err := fileutil.WriteFile(zqkFile, []byte("not-a-dir"), paths.FilePerm600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	if err := WriteCategory(rootWithFile, "lint", CategoryResult{OK: true}); err == nil {
		t.Fatalf("expected WriteCategory error when .zqk is a regular file")
	}
	if err := WriteAggregated(rootWithFile, &AggregatedResult{Categories: map[string]CategoryResult{}}); err == nil {
		t.Fatalf("expected WriteAggregated error when .zqk is a regular file")
	}
	if _, err := Aggregate(rootWithFile); err == nil {
		t.Fatalf("expected Aggregate error when .zqk is a regular file")
	}
	if err := Clear(rootWithFile); err == nil {
		t.Fatalf("expected Clear error when .zqk is a regular file")
	}

	// Case 2: .zqk/pre-commit is a regular file, causing ReadDir non-NotExist error in Aggregate and Clear.
	rootWithPreCommitFile := t.TempDir()
	if err := fileutil.MkdirAll(filepath.Join(rootWithPreCommitFile, paths.ProjectDataDir), paths.DirPerm755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := fileutil.WriteFile(CategoryDir(rootWithPreCommitFile), []byte("file"), paths.FilePerm600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if _, err := Aggregate(rootWithPreCommitFile); err == nil {
		t.Fatalf("expected Aggregate error when pre-commit dir is a file")
	}
	if err := Clear(rootWithPreCommitFile); err == nil {
		t.Fatalf("expected Clear error when pre-commit dir is a file")
	}

	// Case 3: Clear skips subdirectories under .zqk/pre-commit.
	rootWithSubdir := t.TempDir()
	subDir := filepath.Join(CategoryDir(rootWithSubdir), "nested-dir")
	if err := fileutil.MkdirAll(subDir, paths.DirPerm755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := WriteCategory(rootWithSubdir, "lint", CategoryResult{OK: true}); err != nil {
		t.Fatalf("WriteCategory: %v", err)
	}
	if err := Clear(rootWithSubdir); err != nil {
		t.Fatalf("Clear with subdir: %v", err)
	}
}
