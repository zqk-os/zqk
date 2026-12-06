package precommit

import (
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestReadAggregated_CorruptJSON(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	dir := CategoryDir(root)
	if err := fileutil.MkdirAll(dir, paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(AggregatedPath(root), []byte("{corrupt"), paths.FilePerm600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadAggregated(root); err == nil {
		t.Fatal("expected unmarshal error for corrupt results.json")
	}
}

func TestAggregate_SkipsCorruptCategoryAndRejectsFileDir(t *testing.T) {
	t.Parallel()

	// Corrupt category file is skipped cleanly during Aggregate.
	root := t.TempDir()
	dir := CategoryDir(root)
	if err := fileutil.MkdirAll(dir, paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(CategoryPath(root, "corrupt"), []byte("not-json"), paths.FilePerm600); err != nil {
		t.Fatal(err)
	}
	got, err := Aggregate(root)
	if err != nil {
		t.Fatalf("Aggregate with corrupt category failed: %v", err)
	}
	if len(got.Categories) != 0 {
		t.Fatalf("expected corrupt category to be skipped, got %+v", got.Categories)
	}

	// Non-directory path at CategoryDir causes Aggregate and Clear to return ReadDir error.
	badRoot := t.TempDir()
	if err := fileutil.MkdirAll(filepath.Join(badRoot, paths.ProjectDataDir), paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(CategoryDir(badRoot), []byte("i am a file"), paths.FilePerm600); err != nil {
		t.Fatal(err)
	}
	if _, err := Aggregate(badRoot); err == nil {
		t.Fatal("expected Aggregate error when CategoryDir is a regular file")
	}
	if err := Clear(badRoot); err == nil {
		t.Fatal("expected Clear error when CategoryDir is a regular file")
	}
}

func TestClear_SkipsSubdirectories(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	subDir := filepath.Join(CategoryDir(root), "nested")
	if err := fileutil.MkdirAll(subDir, paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	if err := Clear(root); err != nil {
		t.Fatalf("Clear with subdirectory failed: %v", err)
	}
	if _, err := fileutil.Stat(subDir); err != nil {
		t.Fatalf("expected subdirectory to be preserved by Clear, got %v", err)
	}
}
