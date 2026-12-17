package system

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestNewSyncPackageReadmeIndexCmd_Help(t *testing.T) {
	cmd := NewSyncPackageReadmeIndexCmd()
	if cmd == nil || cmd.Name() != "sync-package-readme-index" {
		t.Fatalf("unexpected command: %#v", cmd)
	}
	out, err := executeSystemSubcmd(t, cmd, "--help")
	if err != nil {
		t.Fatalf("help: %v", err)
	}
	if !strings.Contains(out, "dry-run") || !strings.Contains(out, "target") {
		t.Fatalf("help missing flags:\n%s", out)
	}
}

func TestRunSyncPackageReadmeIndex_DryRunNoMutation(t *testing.T) {
	root := t.TempDir()
	pkgDir := filepath.Join(root, "pkg", "alpha")
	if err := fileutil.MkdirAll(pkgDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(pkgDir, "alpha.go"), []byte("// Package alpha provides sync dry-run helpers.\npackage alpha\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write go: %v", err)
	}
	stale := "# stale\n"
	readme := filepath.Join(root, "pkg", "README.md")
	if err := fileutil.WriteFile(readme, []byte(stale), paths.FilePerm644); err != nil {
		t.Fatalf("write readme: %v", err)
	}

	t.Setenv("ZQK_PROJECT_ROOT", root)
	cmd := NewSyncPackageReadmeIndexCmd()
	cmd.SetArgs([]string{"--dry-run", "--format", "json"})
	cmd.SetOut(&strings.Builder{})
	cmd.SetErr(&strings.Builder{})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}
	got, err := fileutil.ReadFile(readme)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if string(got) != stale {
		t.Fatalf("dry-run mutated README")
	}
}

func TestRunSyncPackageReadmeIndex_RefusesSymlink(t *testing.T) {
	root := t.TempDir()
	pkgDir := filepath.Join(root, "pkg", "alpha")
	if err := fileutil.MkdirAll(pkgDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(pkgDir, "alpha.go"), []byte("// Package alpha provides symlink guard helpers.\npackage alpha\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write go: %v", err)
	}
	outside := filepath.Join(root, "outside.md")
	if err := fileutil.WriteFile(outside, []byte("outside\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write outside: %v", err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "pkg", "README.md")); err != nil {
		t.Fatalf("symlink: %v", err)
	}

	t.Setenv("ZQK_PROJECT_ROOT", root)
	cmd := NewSyncPackageReadmeIndexCmd()
	cmd.SetArgs([]string{"--target", "pkg"})
	var errBuf strings.Builder
	cmd.SetOut(&strings.Builder{})
	cmd.SetErr(&errBuf)
	err := cmd.Execute()
	if err == nil {
		t.Fatal("expected symlink refusal")
	}
	if !strings.Contains(err.Error(), "symlinked README") {
		t.Fatalf("unexpected err: %v", err)
	}
}
