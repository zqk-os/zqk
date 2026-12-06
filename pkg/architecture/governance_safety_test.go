package architecture

import (
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestGovernance_AppleDoubleAndBounds(t *testing.T) {
	t.Run("ValidateFileComplexity rejects blank path and non-positive maxLines", func(t *testing.T) {
		if _, err := ValidateFileComplexity("   ", 10); err == nil {
			t.Fatal("expected error for blank path")
		}
		if _, err := ValidateFileComplexity("foo.go", 0); err == nil {
			t.Fatal("expected error for maxLines=0")
		}
	})

	t.Run("ValidateFileComplexity counts empty and trailing-newline files accurately", func(t *testing.T) {
		dir := t.TempDir()
		emptyPath := filepath.Join(dir, "empty.go")
		if err := fileutil.WriteFile(emptyPath, nil, paths.FilePerm644); err != nil {
			t.Fatalf("write empty: %v", err)
		}
		if lines, err := ValidateFileComplexity(emptyPath, 1); err != nil || lines != 0 {
			t.Fatalf("expected 0 lines for empty file, got %d, %v", lines, err)
		}

		twoLinesPath := filepath.Join(dir, "two.go")
		if err := fileutil.WriteFile(twoLinesPath, []byte("package p\nvar x = 1"), paths.FilePerm644); err != nil {
			t.Fatalf("write two: %v", err)
		}
		if lines, err := ValidateFileComplexity(twoLinesPath, 2); err != nil || lines != 2 {
			t.Fatalf("expected 2 lines, got %d, %v", lines, err)
		}
	})

	t.Run("ParsePackageSummary skips AppleDouble sidecar files and rejects blank dir", func(t *testing.T) {
		if _, err := ParsePackageSummary("   "); err == nil {
			t.Fatal("expected error for blank dir")
		}
		dir := t.TempDir()
		if err := fileutil.WriteFile(filepath.Join(dir, "good.go"), []byte("package sample\n"), paths.FilePerm644); err != nil {
			t.Fatalf("write good.go: %v", err)
		}
		// Corrupt AppleDouble sidecar would fail parser.ParseDir if not filtered
		if err := fileutil.WriteFile(filepath.Join(dir, "._good.go"), []byte{0x00, 0x05, 0x16, 0x07}, paths.FilePerm644); err != nil {
			t.Fatalf("write ._good.go: %v", err)
		}
		meta, err := ParsePackageSummary(dir)
		if err != nil {
			t.Fatalf("ParsePackageSummary failed with AppleDouble sidecar: %v", err)
		}
		if meta.FileCount != 1 {
			t.Fatalf("expected FileCount=1, got %d", meta.FileCount)
		}
	})
}
