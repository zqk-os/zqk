package workflowpack

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestResolveModuleRoot_RelativeStartDir(t *testing.T) {
	root, err := ResolveModuleRoot(".")
	if err != nil {
		t.Fatalf("ResolveModuleRoot(\".\") failed: %v", err)
	}
	if !filepath.IsAbs(root) {
		t.Fatalf("expected absolute root, got %q", root)
	}
}

func TestResolveModuleRoot_AbsPathError(t *testing.T) {
	origAbs := absPath
	t.Cleanup(func() { absPath = origAbs })

	sentinel := errors.New("injected abs failure")
	absPath = func(string) (string, error) {
		return "", sentinel
	}

	_, err := ResolveModuleRoot("relative/path")
	if !errors.Is(err, sentinel) {
		t.Fatalf("expected wrapped sentinel error, got %v", err)
	}
	if !strings.Contains(err.Error(), "resolve module root abs") {
		t.Fatalf("expected resolve module root abs context, got %q", err.Error())
	}
}

func TestVerifyKindFiles_RejectsDirectoryEntries(t *testing.T) {
	base := t.TempDir()
	specDirPath := filepath.Join(base, SpecDir, "workflow.yaml")
	if err := fileutil.MkdirAll(specDirPath, 0o755); err != nil {
		t.Fatalf("MkdirAll spec dir: %v", err)
	}
	if err := VerifyKindFiles(base, []string{"workflow"}); err == nil {
		t.Fatalf("expected error when spec path is a directory")
	}

	base2 := t.TempDir()
	if err := fileutil.MkdirAll(filepath.Join(base2, SpecDir), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteSecureFile(filepath.Join(base2, SpecDir, "workflow.yaml"), []byte("ontology: workflow\n")); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.MkdirAll(filepath.Join(base2, LifecycleDir, "workflow_lifecycle.yaml"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := VerifyKindFiles(base2, []string{"workflow"}); err == nil {
		t.Fatalf("expected error when lifecycle path is a directory")
	}
}
