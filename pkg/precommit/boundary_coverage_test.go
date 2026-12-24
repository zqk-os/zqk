package precommit

import (
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func writePrecommitTestFile(t *testing.T, targetPath string, content []byte) {
	t.Helper()
	if err := fileutil.MkdirAll(filepath.Dir(targetPath), paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(targetPath, content, paths.FilePerm600); err != nil {
		t.Fatal(err)
	}
}

func TestReadAggregated_CorruptJSON(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	writePrecommitTestFile(t, AggregatedPath(root), []byte("{corrupt"))
	if _, err := ReadAggregated(root); err == nil {
		t.Fatal("expected unmarshal error for corrupt results.json")
	}
}

func TestAggregate_SkipsCorruptCategoryAndRejectsFileDir(t *testing.T) {
	t.Parallel()

	// Corrupt category file is skipped cleanly during Aggregate.
	root := t.TempDir()
	writePrecommitTestFile(t, CategoryPath(root, "corrupt"), []byte("not-json"))
	got, err := Aggregate(root)
	if err != nil {
		t.Fatalf("Aggregate with corrupt category failed: %v", err)
	}
	if len(got.Categories) != 0 {
		t.Fatalf("expected corrupt category to be skipped, got %+v", got.Categories)
	}

	// Non-directory path at CategoryDir causes Aggregate and Clear to return ReadDir error.
	badRoot := t.TempDir()
	writePrecommitTestFile(t, CategoryDir(badRoot), []byte("i am a file"))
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
