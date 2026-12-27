package app

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func writeWorkspaceWithoutKernel(t *testing.T, configYAML string) string {
	t.Helper()
	root := t.TempDir()
	if err := fileutil.MkdirAll(filepath.Join(root, paths.ProjectDataDir, paths.StateDir), paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(root, paths.ConfigDir, paths.ZqkConfigFileName)
	if err := fileutil.MkdirAll(filepath.Dir(cfgPath), paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteStandardFile(cfgPath, []byte(configYAML)); err != nil {
		t.Fatal(err)
	}
	return root
}

func TestEnsureKernelInitializedForAuth_LiteWorkspaceRejectsWithExpansionHint(t *testing.T) {
	root := writeWorkspaceWithoutKernel(t, "system:\n  profile: \"lite\"\nfeatures:\n  process_graph: false\n")

	err := ensureKernelInitializedForAuth(root)
	if !errors.Is(err, ErrLiteWorkspaceWithoutKernel) {
		t.Fatalf("lite workspace error = %v, want %v", err, ErrLiteWorkspaceWithoutKernel)
	}
	if !strings.Contains(err.Error(), "init --merge") {
		t.Fatalf("lite rejection must name the expansion command: %v", err)
	}
	if strings.Contains(err.Error(), "account schema") {
		t.Fatalf("lite rejection must not leak the misleading account-schema diagnosis: %v", err)
	}
}

func TestEnsureKernelInitializedForAuth_FullWorkspaceWithoutSpecsKeepsInitHint(t *testing.T) {
	root := writeWorkspaceWithoutKernel(t, "project:\n  name: full\n")

	err := ensureKernelInitializedForAuth(root)
	if err == nil {
		t.Fatal("full workspace without RBAC specs must fail closed")
	}
	if errors.Is(err, ErrLiteWorkspaceWithoutKernel) {
		t.Fatalf("non-lite workspace must not report the lite error: %v", err)
	}
	if !strings.Contains(err.Error(), "kernel not initialized") {
		t.Fatalf("non-lite workspace error = %v, want kernel not initialized", err)
	}
}
