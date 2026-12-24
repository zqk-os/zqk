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
	const stale = "# stale\n"
	readme := seedPackageCatalogFixture(t, root, "alpha", "provides sync dry-run helpers.", stale)

	t.Setenv("ZQK_PROJECT_ROOT", root)
	chdirForTest(t, t.TempDir())
	if err := executeSyncPackageReadmeCmd("--dry-run", "--format", "json"); err != nil {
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
	readme := seedPackageCatalogFixture(t, root, "alpha", "provides symlink guard helpers.", "# unused\n")
	if err := fileutil.Remove(readme); err != nil {
		t.Fatalf("remove readme: %v", err)
	}
	outside := filepath.Join(root, "outside.md")
	if err := fileutil.WriteFile(outside, []byte("outside\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write outside: %v", err)
	}
	if err := os.Symlink(outside, readme); err != nil {
		t.Fatalf("symlink: %v", err)
	}

	t.Setenv("ZQK_PROJECT_ROOT", root)
	chdirForTest(t, t.TempDir())
	err := executeSyncPackageReadmeCmd("--target", "pkg")
	if err == nil {
		t.Fatal("expected symlink refusal")
	}
	if !strings.Contains(err.Error(), "symlinked README") {
		t.Fatalf("unexpected err: %v", err)
	}
}

func executeSyncPackageReadmeCmd(args ...string) error {
	cmd := NewSyncPackageReadmeIndexCmd()
	cmd.SetArgs(args)
	cmd.SetOut(&strings.Builder{})
	cmd.SetErr(&strings.Builder{})
	return cmd.Execute()
}

func chdirForTest(t *testing.T, dir string) {
	t.Helper()
	orig, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatalf("chdir %s: %v", dir, err)
	}
	t.Cleanup(func() {
		if chErr := os.Chdir(orig); chErr != nil {
			t.Errorf("restore cwd %s: %v", orig, chErr)
		}
	})
}

func seedPackageCatalogFixture(t *testing.T, root, pkgName, goDoc, staleReadme string) string {
	t.Helper()
	pkgDir := filepath.Join(root, "pkg", pkgName)
	if err := fileutil.MkdirAll(pkgDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir %s: %v", pkgDir, err)
	}
	src := "// Package " + pkgName + " " + goDoc + "\npackage " + pkgName + "\n"
	if err := fileutil.WriteFile(filepath.Join(pkgDir, pkgName+".go"), []byte(src), paths.FilePerm644); err != nil {
		t.Fatalf("write go source: %v", err)
	}
	readme := filepath.Join(root, "pkg", "README.md")
	if err := fileutil.WriteFile(readme, []byte(staleReadme), paths.FilePerm644); err != nil {
		t.Fatalf("write stale readme: %v", err)
	}
	return readme
}

func TestSyncPackageReadmeIndex_Worktree_ResolvesCheckoutOverSeatedRoot(t *testing.T) {
	base := t.TempDir()
	primary := filepath.Join(base, "primary")
	wt := filepath.Join(base, "wt-plan122")

	for _, dir := range []string{
		filepath.Join(primary, paths.ProjectDataDir),
		filepath.Join(primary, paths.GitWorktreeMetadataEntry, "worktrees", "wt-plan122"),
		wt,
	} {
		if err := fileutil.MkdirAll(dir, paths.DirPerm755); err != nil {
			t.Fatalf("mkdir %s: %v", dir, err)
		}
	}
	if err := fileutil.WriteFile(filepath.Join(primary, goModMarkerFile), []byte("module github.com/zqk-os/zqk\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write primary go.mod: %v", err)
	}
	gitFile := filepath.Join(wt, paths.GitWorktreeMetadataEntry)
	gitPtr := "gitdir: " + filepath.Join(primary, paths.GitWorktreeMetadataEntry, "worktrees", "wt-plan122") + "\n"
	if err := fileutil.WriteFile(gitFile, []byte(gitPtr), paths.FilePerm644); err != nil {
		t.Fatalf("write worktree .git file: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(wt, goModMarkerFile), []byte("module github.com/zqk-os/zqk\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write worktree go.mod: %v", err)
	}

	const primaryStale = "# primary repo stale readme\n"
	primaryReadme := seedPackageCatalogFixture(t, primary, "primaryonly", "provides primary-only helpers.", primaryStale)
	wtReadme := seedPackageCatalogFixture(t, wt, "worktreeonly", "provides worktree-only catalog helpers.", "# wt stale\n")

	t.Setenv("ZQK_PROJECT_ROOT", primary)
	chdirForTest(t, filepath.Join(wt, "pkg", "worktreeonly"))

	if err := executeSyncPackageReadmeCmd("--target", "pkg", "--format", "json"); err != nil {
		t.Fatalf("execute in worktree: %v", err)
	}

	gotPrimary, err := fileutil.ReadFile(primaryReadme)
	if err != nil {
		t.Fatalf("read primary readme: %v", err)
	}
	if string(gotPrimary) != primaryStale {
		t.Fatalf("primary repo pkg/README.md was mutated while running from worktree:\n%s", string(gotPrimary))
	}

	gotWT, err := fileutil.ReadFile(wtReadme)
	if err != nil {
		t.Fatalf("read worktree readme: %v", err)
	}
	if !strings.Contains(string(gotWT), "worktreeonly") || strings.Contains(string(gotWT), "primaryonly") {
		t.Fatalf("worktree pkg/README.md did not reflect worktree packages:\n%s", string(gotWT))
	}
}

func TestSyncPackageReadmeIndex_Worktree_FallbackToProjectRootOutsideCheckout(t *testing.T) {
	primary := t.TempDir()
	primaryReadme := seedPackageCatalogFixture(t, primary, "fallbackpkg", "provides fallback catalog helpers.", "# stale\n")

	t.Setenv("ZQK_PROJECT_ROOT", primary)
	chdirForTest(t, t.TempDir())

	if err := executeSyncPackageReadmeCmd("--target", "pkg"); err != nil {
		t.Fatalf("execute fallback: %v", err)
	}
	got, err := fileutil.ReadFile(primaryReadme)
	if err != nil {
		t.Fatalf("read primary readme: %v", err)
	}
	if !strings.Contains(string(got), "fallbackpkg") {
		t.Fatalf("expected ZQK_PROJECT_ROOT fallback to update pkg/README.md, got:\n%s", string(got))
	}
}

func TestSyncPackageReadmeIndex_Worktree_NegativeBoundaries(t *testing.T) {
	t.Run("checkout without pkg or internal fails closed without touching ZQK_PROJECT_ROOT", func(t *testing.T) {
		primary := t.TempDir()
		const primaryStale = "# untouched primary\n"
		primaryReadme := seedPackageCatalogFixture(t, primary, "primarypkg", "provides primary package helpers.", primaryStale)

		emptyWT := t.TempDir()
		if err := fileutil.WriteFile(filepath.Join(emptyWT, goModMarkerFile), []byte("module example.com/empty\n"), paths.FilePerm644); err != nil {
			t.Fatalf("write go.mod: %v", err)
		}

		t.Setenv("ZQK_PROJECT_ROOT", primary)
		chdirForTest(t, emptyWT)

		err := executeSyncPackageReadmeCmd("--target", "all")
		if err == nil || !strings.Contains(err.Error(), "no package catalog directory") {
			t.Fatalf("expected fail-closed no-package-catalog error, got: %v", err)
		}
		gotPrimary, readErr := fileutil.ReadFile(primaryReadme)
		if readErr != nil {
			t.Fatalf("read primary readme: %v", readErr)
		}
		if string(gotPrimary) != primaryStale {
			t.Fatalf("primary repo must remain untouched when empty checkout fails closed")
		}
	})

	t.Run("invalid target fails closed without escaping root", func(t *testing.T) {
		wt := t.TempDir()
		if err := fileutil.WriteFile(filepath.Join(wt, goModMarkerFile), []byte("module example.com/wt\n"), paths.FilePerm644); err != nil {
			t.Fatalf("write go.mod: %v", err)
		}
		_ = seedPackageCatalogFixture(t, wt, "alpha", "provides alpha helpers.", "# stale\n")
		chdirForTest(t, wt)

		err := executeSyncPackageReadmeCmd("--target", "../escape")
		if err == nil || !strings.Contains(err.Error(), "unknown package README catalog target") {
			t.Fatalf("expected invalid target refusal, got: %v", err)
		}
	})

	t.Run("non-checkout directory with unset project root fails closed", func(t *testing.T) {
		t.Setenv("ZQK_PROJECT_ROOT", "")
		t.Setenv("ZQK_TEST_ROOT", "")
		chdirForTest(t, t.TempDir())

		if err := executeSyncPackageReadmeCmd("--target", "pkg"); err == nil {
			t.Fatal("expected non-checkout directory without project root to fail closed")
		}
	})
}
