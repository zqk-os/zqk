package vet

import (
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestCheckDocsAndTestExecSkipAppleDoubleAndSymlinks(t *testing.T) {
	root := t.TempDir()

	// Docs: binary AppleDouble sidecar and symlinked markdown containing a forbidden pattern must be skipped.
	docsDir := filepath.Join(root, "docs", "guides")
	if err := fileutil.MkdirAll(docsDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir docsDir: %v", err)
	}
	// Trigger text that would produce a finding if scanned.
	leakContent := "# Guide\nSee BLI-1790000000000000000-deadbeef for details.\n"
	if err := fileutil.WriteFile(filepath.Join(docsDir, "._GUIDE.md"), []byte(leakContent), paths.FilePerm644); err != nil {
		t.Fatalf("write sidecar md: %v", err)
	}
	outsideMD := filepath.Join(t.TempDir(), "outside.md")
	if err := fileutil.WriteFile(outsideMD, []byte(leakContent), paths.FilePerm644); err != nil {
		t.Fatalf("write outside md: %v", err)
	}
	if err := fileutil.Symlink(outsideMD, filepath.Join(docsDir, "linked.md")); err != nil {
		t.Fatalf("symlink md: %v", err)
	}

	docFindings, err := CheckDocumentationQuality(root, nil)
	if err != nil {
		t.Fatalf("CheckDocumentationQuality: %v", err)
	}
	if len(docFindings) != 0 {
		t.Fatalf("expected 0 findings when only AppleDouble/symlink docs have leaks, got %#v", docFindings)
	}

	// Test exec: AppleDouble sidecar and symlinked *_test.go must be skipped.
	pkgDir := filepath.Join(root, "pkg", "sample")
	if err := fileutil.MkdirAll(pkgDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir pkgDir: %v", err)
	}
	badTest := "package sample\nimport \"os/exec\"\nfunc TestX() { _ = exec.Command(\"echo\") }\n"
	if err := fileutil.WriteFile(filepath.Join(pkgDir, "._sample_test.go"), []byte(badTest), paths.FilePerm644); err != nil {
		t.Fatalf("write sidecar test: %v", err)
	}
	outsideTest := filepath.Join(t.TempDir(), "outside_test.go")
	if err := fileutil.WriteFile(outsideTest, []byte(badTest), paths.FilePerm644); err != nil {
		t.Fatalf("write outside test: %v", err)
	}
	if err := fileutil.Symlink(outsideTest, filepath.Join(pkgDir, "linked_test.go")); err != nil {
		t.Fatalf("symlink test: %v", err)
	}

	execFindings, err := CheckTestSubprocessHygiene(root, nil)
	if err != nil {
		t.Fatalf("CheckTestSubprocessHygiene: %v", err)
	}
	if len(execFindings) != 0 {
		t.Fatalf("expected 0 findings when only AppleDouble/symlink test files call exec.Command, got %#v", execFindings)
	}
}
