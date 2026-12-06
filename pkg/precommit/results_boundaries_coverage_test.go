package precommit

import (
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestPrecommit_WriteReadAggregateClear_FilesystemErrorBoundaries(t *testing.T) {
	t.Parallel()

	// Create a regular file to act as an invalid projectRoot (blocks MkdirAll/ReadDir).
	blockerRoot := filepath.Join(t.TempDir(), "not-a-dir")
	if err := fileutil.WriteFile(blockerRoot, []byte("file"), paths.FilePerm644); err != nil {
		t.Fatalf("seed blocker file: %v", err)
	}

	if err := WriteCategory(blockerRoot, "lint", CategoryResult{OK: true}); err == nil {
		t.Fatal("expected WriteCategory error when projectRoot is a regular file")
	}
	if err := WriteAggregated(blockerRoot, &AggregatedResult{Block: false}); err == nil {
		t.Fatal("expected WriteAggregated error when projectRoot is a regular file")
	}
	if _, err := Aggregate(blockerRoot); err == nil {
		t.Fatal("expected Aggregate error when projectRoot is a regular file")
	}
	if err := Clear(blockerRoot); err == nil {
		t.Fatal("expected Clear error when projectRoot is a regular file")
	}
}

func TestPrecommit_AggregateAndReadClear_EdgeEntries(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	catDir := CategoryDir(root)
	if err := fileutil.MkdirAll(catDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir catDir: %v", err)
	}

	// Subdirectory inside pre-commit dir (should be skipped by both Aggregate and Clear).
	nestedDir := filepath.Join(catDir, "nested-subdir")
	if err := fileutil.MkdirAll(nestedDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir nestedDir: %v", err)
	}
	// Staging last-* file, non-json file, and corrupt category json (all skipped by Aggregate).
	for name, body := range map[string]string{
		lastPrefix + "lint.json": `{"ok":true}`,
		"readme.txt":             "ignore me",
		"corrupt.json":           "{not-valid-json",
	} {
		if err := fileutil.WriteFile(filepath.Join(catDir, name), []byte(body), paths.FilePerm644); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}

	agg, err := Aggregate(root)
	if err != nil {
		t.Fatalf("Aggregate: %v", err)
	}
	if agg.Block || len(agg.Categories) != 0 {
		t.Fatalf("expected clean empty aggregation after skipping non-category entries, got %+v", agg)
	}

	// ReadAggregated initializes nil Categories map when results.json omits categories.
	if err := fileutil.WriteFile(AggregatedPath(root), []byte(`{"block":false,"categories":null}`), paths.FilePerm644); err != nil {
		t.Fatalf("write null categories results.json: %v", err)
	}
	loaded, err := ReadAggregated(root)
	if err != nil {
		t.Fatalf("ReadAggregated(null categories): %v", err)
	}
	if loaded.Categories == nil {
		t.Fatal("expected ReadAggregated to initialize non-nil Categories map")
	}

	// Clear removes files while skipping subdirectories.
	if err := Clear(root); err != nil {
		t.Fatalf("Clear: %v", err)
	}
	if _, err := fileutil.Stat(nestedDir); err != nil {
		t.Fatalf("expected Clear to preserve nested subdirectory: %v", err)
	}
}
