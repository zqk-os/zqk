package agentrules

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func setupPreCommitTestRepo(t *testing.T, branch string) (string, string) {
	t.Helper()
	root := repoRoot(t)
	hookSrc := filepath.Join(root, "tools", "git-hooks", "pre-commit")
	hookBytes, err := fileutil.ReadFile(hookSrc)
	if err != nil {
		t.Fatalf("read %s: %v", hookSrc, err)
	}

	dir := t.TempDir()
	runGit := func(args ...string) {
		t.Helper()
		cmd := testkit.ManagedCommand(t, t.Context(), "git", args...) //nolint:gosec
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	runGit("init")
	runGit("config", "user.email", "gate@test")
	runGit("config", "user.name", "gate")
	runGit("checkout", "-b", branch)

	if err := fileutil.EnsureDir(filepath.Join(dir, "bin")); err != nil {
		t.Fatalf("mkdir bin: %v", err)
	}
	stubBin := filepath.Join(dir, "bin", "zqk")
	if err := fileutil.WriteFile(stubBin, []byte("#!/bin/sh\nexit 0\n"), paths.FilePerm755); err != nil {
		t.Fatalf("write stub zqk: %v", err)
	}
	if err := fileutil.EnsureDir(filepath.Join(dir, paths.ProjectDataDir)); err != nil {
		t.Fatalf("mkdir .zqk: %v", err)
	}
	hookDst := filepath.Join(dir, "pre-commit.sh")
	if err := fileutil.WriteFile(hookDst, hookBytes, paths.FilePerm755); err != nil {
		t.Fatalf("write hook copy: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(dir, "README"), []byte("x\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write README: %v", err)
	}
	runGit("add", "README")
	runGit("commit", "-m", "base")
	return dir, hookDst
}

func TestForbidGitCleanProcess_blocksStashUntracked(t *testing.T) {
	t.Parallel()
	dir, hookDst := setupPreCommitTestRepo(t, "feature/cas-membrane-test")

	// Tampered CAS object (64-hex filename whose content hash does not match) must be blocked fail-closed.
	tamperedRel := filepath.Join(paths.ProcessDir, "backlog_items", strings.Repeat("a", 64)+".yaml")
	tamperedPath := filepath.Join(dir, tamperedRel)
	if err := fileutil.EnsureDir(filepath.Dir(tamperedPath)); err != nil {
		t.Fatalf("mkdir process dir: %v", err)
	}
	if err := fileutil.WriteFile(tamperedPath, []byte("id: BLI-TEST\nstatus: originated\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write tampered CAS file: %v", err)
	}
	addCmd := testkit.ManagedCommand(t, t.Context(), "git", "add", tamperedRel) //nolint:gosec
	addCmd.Dir = dir
	if out, err := addCmd.CombinedOutput(); err != nil {
		t.Fatalf("git add tampered CAS file: %v\n%s", err, out)
	}

	cmd := testkit.ManagedCommand(t, t.Context(), "sh", hookDst) //nolint:gosec
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("tampered CAS file should be blocked by pre-commit hook, got exit 0\n%s", out)
	}
	if !strings.Contains(string(out), "CAS Membrane Violation") {
		t.Fatalf("expected CAS Membrane Violation diagnostic, got:\n%s", out)
	}
}

func TestScanStashForProcessCAS_emptyStashExitsZero(t *testing.T) {
	t.Parallel()
	dir, hookDst := setupPreCommitTestRepo(t, "feature/empty-stash-test")

	cmd := testkit.ManagedCommand(t, t.Context(), "sh", hookDst) //nolint:gosec
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("clean staged repo on topic branch should exit 0: %v\n%s", err, out)
	}
}
