package main

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestRunCanonicalNoRewrite(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	readme := filepath.Join(root, "README.md")
	orig := "Run `zqk system doctor` to verify.\n"
	if err := fileutil.WriteStandardFile(readme, []byte(orig)); err != nil {
		t.Fatalf("write README: %v", err)
	}

	if err := run(root); err != nil {
		t.Fatalf("run() unexpected error: %v", err)
	}

	got, err := fileutil.ReadFile(readme)
	if err != nil {
		t.Fatalf("read README: %v", err)
	}
	if string(got) != orig {
		t.Fatalf("canonical run mutated README: got %q, want %q", string(got), orig)
	}
}

func TestRunCustomBrandRewritesDocsAndOnboarding(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	cfgDir := filepath.Join(root, "config")
	if err := fileutil.MkdirAll(cfgDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir config: %v", err)
	}
	cfg := "brand:\n  executable_name: \"  acme-cli  \"\n"
	if err := fileutil.WriteStandardFile(filepath.Join(cfgDir, "zqk.yaml"), []byte(cfg)); err != nil {
		t.Fatalf("write zqk.yaml: %v", err)
	}

	readme := filepath.Join(root, "README.md")
	if err := fileutil.WriteStandardFile(readme, []byte("Run `zqk workflow whats-next`.\n")); err != nil {
		t.Fatalf("write README: %v", err)
	}

	onbDir := filepath.Join(root, "docs", "onboarding")
	if err := fileutil.MkdirAll(onbDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir onboarding: %v", err)
	}
	onbDoc := filepath.Join(onbDir, "FIRST.md")
	if err := fileutil.WriteStandardFile(onbDoc, []byte("Use `zqk system doctor`.\n")); err != nil {
		t.Fatalf("write FIRST.md: %v", err)
	}
	nonMD := filepath.Join(onbDir, "notes.txt")
	if err := fileutil.WriteStandardFile(nonMD, []byte("Keep `zqk system doctor`.\n")); err != nil {
		t.Fatalf("write notes.txt: %v", err)
	}

	if err := run(root); err != nil {
		t.Fatalf("run() unexpected error: %v", err)
	}

	gotReadme, err := fileutil.ReadFile(readme)
	if err != nil {
		t.Fatalf("read README: %v", err)
	}
	if !strings.Contains(string(gotReadme), "acme-cli workflow whats-next") {
		t.Fatalf("expected README rewrite, got %q", string(gotReadme))
	}

	gotOnb, err := fileutil.ReadFile(onbDoc)
	if err != nil {
		t.Fatalf("read FIRST.md: %v", err)
	}
	if !strings.Contains(string(gotOnb), "acme-cli system doctor") {
		t.Fatalf("expected onboarding rewrite, got %q", string(gotOnb))
	}

	gotTxt, err := fileutil.ReadFile(nonMD)
	if err != nil {
		t.Fatalf("read notes.txt: %v", err)
	}
	if !strings.Contains(string(gotTxt), "zqk system doctor") {
		t.Fatalf("non-markdown file should not be rewritten, got %q", string(gotTxt))
	}
}

func TestRunReturnsErrorWhenProductDocIsDirectory(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	cfgDir := filepath.Join(root, "config")
	if err := fileutil.MkdirAll(cfgDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir config: %v", err)
	}
	if err := fileutil.WriteStandardFile(filepath.Join(cfgDir, "zqk.yaml"), []byte("brand:\n  executable_name: acme-cli\n")); err != nil {
		t.Fatalf("write zqk.yaml: %v", err)
	}
	// Make README.md a directory so ReadFile fails with a non-ENOENT error.
	if err := fileutil.MkdirAll(filepath.Join(root, "README.md"), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir README.md: %v", err)
	}

	if err := run(root); err == nil {
		t.Fatal("expected error when README.md is a directory, got nil")
	}
}
