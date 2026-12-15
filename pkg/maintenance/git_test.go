package maintenance

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/execwrap"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/testkit"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestPruneQuarantinedRefs_canceledContextStopsEarly(t *testing.T) {
	tmpDir := t.TempDir()
	initCmd := testkit.ManagedCommand(t, t.Context(), "git", "init")
	initCmd.Dir = tmpDir
	if err := initCmd.Run(); err != nil {
		t.Fatalf("git init: %v", err)
	}
	for _, args := range [][]string{
		{"git", "config", "user.name", "test"},
		{"git", "config", "user.email", "test@example.com"},
		{"git", "checkout", "-b", "main"},
		{"git", "commit", "--allow-empty", "-m", "initial"},
	} {
		c := testkit.ManagedCommand(t, t.Context(), args[0], args[1:]...)
		c.Dir = tmpDir
		if err := c.Run(); err != nil {
			t.Fatalf("%v: %v", args, err)
		}
	}
	svc := NewGitMaintenanceService(tmpDir)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := svc.PruneQuarantinedRefs(ctx, time.Hour)
	if err == nil {
		t.Fatal("expected context canceled error")
	}
}

func TestPruneQuarantinedRefs(t *testing.T) {
	tmpDir := t.TempDir()

	// Init dummy git repo
	initCmd := testkit.ManagedCommand(t, t.Context(), "git", "init")
	initCmd.Dir = tmpDir
	if err := initCmd.Run(); err != nil {
		t.Fatalf("failed to init git: %v", err)
	}

	configCmd1 := testkit.ManagedCommand(t, t.Context(), "git", "config", "user.name", "test")
	configCmd1.Dir = tmpDir
	_ = configCmd1.Run()
	configCmd2 := testkit.ManagedCommand(t, t.Context(), "git", "config", "user.email", "test@example.com")
	configCmd2.Dir = tmpDir
	_ = configCmd2.Run()

	checkoutCmd := testkit.ManagedCommand(t, t.Context(), "git", "checkout", "-b", "main")
	checkoutCmd.Dir = tmpDir
	_ = checkoutCmd.Run()

	commitCmd := testkit.ManagedCommand(t, t.Context(), "git", "commit", "--allow-empty", "-m", "initial commit")
	commitCmd.Dir = tmpDir
	if err := commitCmd.Run(); err != nil {
		t.Fatalf("failed to commit: %v", err)
	}

	// Create a branch to quarantine
	branchName := "test-quarantine"
	branchCmd := testkit.ManagedCommand(t, t.Context(), "git", "branch", branchName)
	branchCmd.Dir = tmpDir
	if err := branchCmd.Run(); err != nil {
		t.Fatalf("failed to create branch: %v", err)
	}

	// Soft-delete to refs/archive/test-quarantine
	archiveRef := "refs/archive/" + branchName
	updateCmd := testkit.ManagedCommand(t, t.Context(), "git", "update-ref", archiveRef, branchName)
	updateCmd.Dir = tmpDir
	if err := updateCmd.Run(); err != nil {
		t.Fatalf("failed to update-ref: %v", err)
	}

	// Delete local branch
	delCmd := testkit.ManagedCommand(t, t.Context(), "git", "branch", "-D", branchName)
	delCmd.Dir = tmpDir
	_ = delCmd.Run()

	svc := NewGitMaintenanceService(tmpDir)
	ctx := context.Background()

	// 1. Prune with 1 hour threshold (should prune since the commit we created is brand new but within 1 hour threshold)
	count, err := svc.PruneQuarantinedRefs(ctx, 1*time.Hour)
	if err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}
	if count != 0 {
		t.Errorf("expected 0 pruned refs, got: %d", count)
	}

	// Verify the ref still exists
	showCmd := testkit.ManagedCommand(t, t.Context(), "git", "show-ref", "--verify", "--quiet", archiveRef)
	showCmd.Dir = tmpDir
	if err := showCmd.Run(); err != nil {
		t.Errorf("expected archived ref to still exist")
	}

	// 2. Prune with negative duration or 0 threshold (should prune since 0s is >= age of commit)
	count, err = svc.PruneQuarantinedRefs(ctx, -1*time.Second)
	if err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}
	if count != 1 {
		t.Errorf("expected 1 pruned ref, got: %d", count)
	}

	// Verify the ref was deleted
	showCmd = testkit.ManagedCommand(t, t.Context(), "git", "show-ref", "--verify", "--quiet", archiveRef)
	showCmd.Dir = tmpDir
	if err := showCmd.Run(); err == nil {
		t.Errorf("expected archived ref to be deleted")
	}
}

// setupRepoWithBareOrigin creates a local git repo connected to a local bare origin remote.
func setupRepoWithBareOrigin(t *testing.T) (repoDir, bareOrigin string, svc *GitMaintenanceService) {
	t.Helper()
	bareOrigin = filepath.Join(t.TempDir(), "origin.git")
	initBare := execwrap.Command("git", "init", "--bare", bareOrigin)
	if out, err := initBare.CombinedOutput(); err != nil {
		t.Fatalf("git init --bare: %v\n%s", err, string(out))
	}

	repoDir = t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := execwrap.Command("git", args...)
		cmd.Dir = repoDir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
	}
	run("init", "-b", "main")
	run("config", "user.name", "ZQK Test")
	run("config", "user.email", "test@zqk.dev")
	if err := fileutil.WriteFile(filepath.Join(repoDir, "README.md"), []byte("init\n"), paths.FilePerm644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	run("add", "README.md")
	run("commit", "-m", "initial")
	run("remote", "add", "origin", bareOrigin)
	run("push", "-u", "origin", "main")

	return repoDir, bareOrigin, NewGitMaintenanceService(repoDir)
}

func createCommitOnBranch(t *testing.T, repoDir, branch, file, content, date string, pushOrigin bool) {
	t.Helper()
	run := func(env []string, args ...string) {
		t.Helper()
		cmd := execwrap.Command("git", args...)
		cmd.Dir = repoDir
		if len(env) > 0 {
			cmd.Env = append(os.Environ(), env...)
		}
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
	}
	run(nil, "checkout", "-b", branch, "main")
	if err := fileutil.WriteFile(filepath.Join(repoDir, file), []byte(content), paths.FilePerm644); err != nil {
		t.Fatalf("WriteFile %s: %v", file, err)
	}
	run(nil, "add", file)
	var env []string
	if date != "" {
		env = []string{"GIT_AUTHOR_DATE=" + date, "GIT_COMMITTER_DATE=" + date}
	}
	run(env, "commit", "-m", "commit on "+branch)
	if pushOrigin {
		run(nil, "push", "-u", "origin", branch)
	}
	run(nil, "checkout", "main")
}

func installFakeGH(t *testing.T, prStates map[string]string, logFile string) {
	t.Helper()
	fakeBinDir := t.TempDir()
	var cases strings.Builder
	for branch, state := range prStates {
		fmt.Fprintf(&cases, "    %q)\n      echo '[{\"headRefName\":%q,\"state\":%q}]'\n      ;;\n", branch, branch, state)
	}
	logLine := ""
	if logFile != "" {
		logLine = fmt.Sprintf("echo \"$@\" >> %q\n", logFile)
	}
	script := fmt.Sprintf(`#!/bin/sh
%sif [ "$1" = "pr" ] && [ "$2" = "close" ]; then
  echo "FORBIDDEN: gh pr close invoked" >&2
  exit 99
fi
if [ "$1" = "pr" ] && [ "$2" = "list" ]; then
  head=""
  shift 2
  while [ "$#" -gt 0 ]; do
    if [ "$1" = "--head" ]; then
      head="$2"
      shift 2
      continue
    fi
    shift
  done
  case "$head" in
%s    *)
      echo '[]'
      ;;
  esac
  exit 0
fi
exit 1
`, logLine, cases.String())

	if err := fileutil.WriteFile(filepath.Join(fakeBinDir, "gh"), []byte(script), paths.FilePerm700); err != nil {
		t.Fatalf("WriteFile fake gh: %v", err)
	}
	t.Setenv("PATH", fakeBinDir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func localBranchExists(t *testing.T, repoDir, branch string) bool {
	t.Helper()
	cmd := execwrap.Command("git", "show-ref", "--verify", "--quiet", "refs/heads/"+branch)
	cmd.Dir = repoDir
	return cmd.Run() == nil
}

func remoteBranchExists(t *testing.T, bareOrigin, branch string) bool {
	t.Helper()
	cmd := execwrap.Command("git", "show-ref", "--verify", "--quiet", "refs/heads/"+branch)
	cmd.Dir = bareOrigin
	return cmd.Run() == nil
}

func TestPruneStaleBranches_UnreachableSecondaryRemoteSucceeds(t *testing.T) {
	repoDir, _, svc := setupRepoWithBareOrigin(t)
	ctx := context.Background()

	// Add a dead/unreachable secondary remote (simulating stale contributor fork).
	if err := svc.runGit(ctx, "remote", "add", "dead-fork", filepath.Join(t.TempDir(), "nonexistent.git")); err != nil {
		t.Fatalf("add dead-fork remote: %v", err)
	}

	createCommitOnBranch(t, repoDir, "feat/merged-ok", "ok.txt", "ok\n", "2020-01-01T00:00:00Z", true)
	installFakeGH(t, map[string]string{
		"feat/merged-ok": "MERGED",
	}, "")

	res, err := svc.PruneStaleBranchesWithOptions(ctx, PruneOptions{
		InactiveDuration: 24 * time.Hour,
		TargetBranches:   []string{"origin/main"},
	})
	if err != nil {
		t.Fatalf("expected unreachable secondary remote to warn and succeed, got error: %v", err)
	}
	if len(res.RemoteWarnings) != 1 || !strings.Contains(res.RemoteWarnings[0], "dead-fork") {
		t.Fatalf("expected 1 remote warning mentioning dead-fork, got: %v", res.RemoteWarnings)
	}
	if len(res.Deleted) != 1 || res.Deleted[0].Branch != "feat/merged-ok" {
		t.Fatalf("expected feat/merged-ok to be pruned, got: %+v", res.Deleted)
	}
	if localBranchExists(t, repoDir, "feat/merged-ok") {
		t.Fatalf("expected feat/merged-ok local branch to be deleted")
	}
}

func TestPruneStaleBranches_OpenPRNeverTouchedOrClosed(t *testing.T) {
	repoDir, bareOrigin, svc := setupRepoWithBareOrigin(t)
	ctx := context.Background()

	// Branch with OPEN PR and >7 days old (from 2020).
	createCommitOnBranch(t, repoDir, "feat/open-old-pr", "open.txt", "wip\n", "2020-01-01T00:00:00Z", true)
	ghLog := filepath.Join(t.TempDir(), "gh.log")
	installFakeGH(t, map[string]string{
		"feat/open-old-pr": "OPEN",
	}, ghLog)

	res, err := svc.PruneStaleBranchesWithOptions(ctx, PruneOptions{
		InactiveDuration: 24 * time.Hour,
		TargetBranches:   []string{"origin/main"},
	})
	if err != nil {
		t.Fatalf("PruneStaleBranchesWithOptions failed: %v", err)
	}
	if len(res.Deleted) != 0 {
		t.Fatalf("expected 0 deleted branches for OPEN PR, got: %+v", res.Deleted)
	}
	if !localBranchExists(t, repoDir, "feat/open-old-pr") {
		t.Fatalf("local branch with OPEN PR must NEVER be deleted")
	}
	if !remoteBranchExists(t, bareOrigin, "feat/open-old-pr") {
		t.Fatalf("remote branch with OPEN PR must NEVER be deleted")
	}

	logBytes, err := fileutil.ReadFile(ghLog)
	if err != nil {
		t.Fatalf("read gh log: %v", err)
	}
	if strings.Contains(string(logBytes), "pr close") {
		t.Fatalf("gh pr close must NEVER be called; log:\n%s", string(logBytes))
	}
	if !strings.Contains(string(logBytes), "--head feat/open-old-pr") {
		t.Fatalf("expected per-branch --head query to avoid --limit 1000 truncation; log:\n%s", string(logBytes))
	}
}

func TestPruneStaleBranches_ClosedUnmergedPRNeverDeleted(t *testing.T) {
	repoDir, bareOrigin, svc := setupRepoWithBareOrigin(t)
	ctx := context.Background()

	createCommitOnBranch(t, repoDir, "feat/closed-unmerged", "closed.txt", "unmerged\n", "2020-01-01T00:00:00Z", true)
	installFakeGH(t, map[string]string{
		"feat/closed-unmerged": "CLOSED",
	}, "")

	res, err := svc.PruneStaleBranchesWithOptions(ctx, PruneOptions{
		InactiveDuration: 24 * time.Hour,
		TargetBranches:   []string{"origin/main"},
	})
	if err != nil {
		t.Fatalf("PruneStaleBranchesWithOptions failed: %v", err)
	}
	if len(res.Deleted) != 0 {
		t.Fatalf("expected 0 deleted branches for CLOSED-unmerged PR, got: %+v", res.Deleted)
	}
	if !localBranchExists(t, repoDir, "feat/closed-unmerged") {
		t.Fatalf("local branch with CLOSED-unmerged PR must NEVER be deleted")
	}
	if !remoteBranchExists(t, bareOrigin, "feat/closed-unmerged") {
		t.Fatalf("remote branch with CLOSED-unmerged PR must NEVER be deleted")
	}
}

func TestPruneStaleBranches_SquashMergedGoneUpstreamPruned(t *testing.T) {
	repoDir, _, svc := setupRepoWithBareOrigin(t)
	ctx := context.Background()

	// Create branch with recent commit, push to origin, then delete remote branch on origin
	// to simulate GitHub squash-merge + automatic remote branch deletion (upstream becomes [gone]).
	createCommitOnBranch(t, repoDir, "feat/squash-merged", "squash.txt", "squashed\n", "", true)
	if err := svc.runGit(ctx, "push", "origin", "--delete", "feat/squash-merged"); err != nil {
		t.Fatalf("delete remote branch to simulate squash-merge: %v", err)
	}

	installFakeGH(t, map[string]string{
		"feat/squash-merged": "MERGED",
	}, "")

	res, err := svc.PruneStaleBranchesWithOptions(ctx, PruneOptions{
		InactiveDuration: 24 * time.Hour,
		TargetBranches:   []string{"origin/main"},
	})
	if err != nil {
		t.Fatalf("PruneStaleBranchesWithOptions failed: %v", err)
	}
	if len(res.Deleted) != 1 || res.Deleted[0].Branch != "feat/squash-merged" {
		t.Fatalf("expected feat/squash-merged to be pruned, got: %+v", res.Deleted)
	}
	if localBranchExists(t, repoDir, "feat/squash-merged") {
		t.Fatalf("expected local squash-merged [gone] branch to be deleted")
	}
	// Verify quarantine archive ref was created before local deletion.
	cmd := execwrap.Command("git", "show-ref", "--verify", "--quiet", "refs/archive/feat/squash-merged")
	cmd.Dir = repoDir
	if err := cmd.Run(); err != nil {
		t.Fatalf("expected quarantine ref refs/archive/feat/squash-merged to exist")
	}
}

func TestPruneStaleBranches_WorktreeCheckedOutBranchSkippedAndReported(t *testing.T) {
	repoDir, _, svc := setupRepoWithBareOrigin(t)
	ctx := context.Background()

	createCommitOnBranch(t, repoDir, "feat/in-worktree", "wt.txt", "wt\n", "2020-01-01T00:00:00Z", true)
	wtPath := filepath.Join(t.TempDir(), "wt-active")
	if err := svc.runGit(ctx, "worktree", "add", wtPath, "feat/in-worktree"); err != nil {
		t.Fatalf("git worktree add: %v", err)
	}

	installFakeGH(t, map[string]string{
		"feat/in-worktree": "MERGED",
	}, "")

	res, err := svc.PruneStaleBranchesWithOptions(ctx, PruneOptions{
		InactiveDuration: 24 * time.Hour,
		TargetBranches:   []string{"origin/main"},
	})
	if err != nil {
		t.Fatalf("PruneStaleBranchesWithOptions failed: %v", err)
	}
	if len(res.Deleted) != 0 {
		t.Fatalf("expected 0 deleted branches for worktree-checked-out branch, got: %+v", res.Deleted)
	}
	if len(res.SkippedWorktree) != 1 || res.SkippedWorktree[0].Branch != "feat/in-worktree" {
		t.Fatalf("expected feat/in-worktree in SkippedWorktree, got: %+v", res.SkippedWorktree)
	}
	if !localBranchExists(t, repoDir, "feat/in-worktree") {
		t.Fatalf("branch checked out in worktree must NOT be deleted")
	}
	if _, err := fileutil.Stat(wtPath); err != nil {
		t.Fatalf("worktree directory must NOT be removed: %v", err)
	}
}

func TestPruneStaleBranches_ProtectedBranchesSkipped(t *testing.T) {
	repoDir, bareOrigin, svc := setupRepoWithBareOrigin(t)
	ctx := context.Background()

	protected := []string{"integration/pri-001", "release/v1.0.0"}
	for _, b := range protected {
		createCommitOnBranch(t, repoDir, b, strings.ReplaceAll(b, "/", "_")+".txt", "protected\n", "2020-01-01T00:00:00Z", true)
	}

	// Even if gh reported them as MERGED, protected branches must NEVER be deleted.
	installFakeGH(t, map[string]string{
		"main":                "MERGED",
		"integration/pri-001": "MERGED",
		"release/v1.0.0":      "MERGED",
	}, "")

	res, err := svc.PruneStaleBranchesWithOptions(ctx, PruneOptions{
		InactiveDuration: 24 * time.Hour,
		TargetBranches:   []string{"origin/main"},
	})
	if err != nil {
		t.Fatalf("PruneStaleBranchesWithOptions failed: %v", err)
	}
	if len(res.Deleted) != 0 {
		t.Fatalf("expected 0 deleted branches, got: %+v", res.Deleted)
	}
	for _, b := range append([]string{"main"}, protected...) {
		if !localBranchExists(t, repoDir, b) {
			t.Fatalf("protected local branch %s must NOT be deleted", b)
		}
		if !remoteBranchExists(t, bareOrigin, b) {
			t.Fatalf("protected remote branch %s must NOT be deleted", b)
		}
	}
}

func TestPruneStaleBranches_GHUnavailableFailsClosed(t *testing.T) {
	repoDir, bareOrigin, svc := setupRepoWithBareOrigin(t)
	ctx := context.Background()

	createCommitOnBranch(t, repoDir, "feat/old-branch", "old.txt", "old\n", "2020-01-01T00:00:00Z", true)

	// Point PATH to a directory with a git wrapper (so git works) but NO gh binary.
	gitPath, err := exec.LookPath("git")
	if err != nil {
		t.Fatalf("LookPath git: %v", err)
	}
	noGHBin := t.TempDir()
	gitWrapper := fmt.Sprintf("#!/bin/sh\nexec %q \"$@\"\n", gitPath)
	if err := fileutil.WriteFile(filepath.Join(noGHBin, "git"), []byte(gitWrapper), paths.FilePerm700); err != nil {
		t.Fatalf("write git wrapper: %v", err)
	}
	t.Setenv("PATH", noGHBin)

	_, err = svc.PruneStaleBranchesWithOptions(ctx, PruneOptions{
		InactiveDuration: 24 * time.Hour,
		TargetBranches:   []string{"origin/main"},
	})
	if err == nil {
		t.Fatalf("expected fail-closed error when gh is unavailable")
	}
	if !localBranchExists(t, repoDir, "feat/old-branch") {
		t.Fatalf("local branch must NOT be deleted when gh is unavailable")
	}
	if !remoteBranchExists(t, bareOrigin, "feat/old-branch") {
		t.Fatalf("remote branch must NOT be deleted when gh is unavailable")
	}
}

func TestPruneStaleBranches_GHUnauthenticatedFailsClosed(t *testing.T) {
	repoDir, bareOrigin, svc := setupRepoWithBareOrigin(t)
	ctx := context.Background()

	createCommitOnBranch(t, repoDir, "feat/old-branch", "old.txt", "old\n", "2020-01-01T00:00:00Z", true)

	// Fake gh that fails with auth error.
	fakeBinDir := t.TempDir()
	ghScript := "#!/bin/sh\necho 'To get started with GitHub CLI, please run: gh auth login' >&2\nexit 4\n"
	if err := fileutil.WriteFile(filepath.Join(fakeBinDir, "gh"), []byte(ghScript), paths.FilePerm700); err != nil {
		t.Fatalf("WriteFile fake gh: %v", err)
	}
	t.Setenv("PATH", fakeBinDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	_, err := svc.PruneStaleBranchesWithOptions(ctx, PruneOptions{
		InactiveDuration: 24 * time.Hour,
		TargetBranches:   []string{"origin/main"},
	})
	if err == nil {
		t.Fatalf("expected fail-closed error when gh is unauthenticated")
	}
	if !localBranchExists(t, repoDir, "feat/old-branch") {
		t.Fatalf("local branch must NOT be deleted when gh fails")
	}
	if !remoteBranchExists(t, bareOrigin, "feat/old-branch") {
		t.Fatalf("remote branch must NOT be deleted when gh fails")
	}
}

func TestPruneStaleBranches_DryRunReportsWithoutDeleting(t *testing.T) {
	repoDir, bareOrigin, svc := setupRepoWithBareOrigin(t)
	ctx := context.Background()

	createCommitOnBranch(t, repoDir, "feat/dry-run-merged", "dry.txt", "dry\n", "2020-01-01T00:00:00Z", true)
	installFakeGH(t, map[string]string{
		"feat/dry-run-merged": "MERGED",
	}, "")

	res, err := svc.PruneStaleBranchesWithOptions(ctx, PruneOptions{
		InactiveDuration: 24 * time.Hour,
		TargetBranches:   []string{"origin/main"},
		DryRun:           true,
	})
	if err != nil {
		t.Fatalf("PruneStaleBranchesWithOptions(DryRun) failed: %v", err)
	}
	if !res.DryRun {
		t.Fatalf("expected res.DryRun == true")
	}
	if len(res.Deleted) != 0 {
		t.Fatalf("expected 0 deleted in dry-run, got: %+v", res.Deleted)
	}
	if len(res.WouldDelete) != 1 || res.WouldDelete[0].Branch != "feat/dry-run-merged" {
		t.Fatalf("expected feat/dry-run-merged in WouldDelete, got: %+v", res.WouldDelete)
	}
	if !localBranchExists(t, repoDir, "feat/dry-run-merged") {
		t.Fatalf("dry-run must NOT delete local branch")
	}
	if !remoteBranchExists(t, bareOrigin, "feat/dry-run-merged") {
		t.Fatalf("dry-run must NOT delete remote branch")
	}
	// Verify no archive ref created during dry-run.
	cmd := execwrap.Command("git", "show-ref", "--verify", "--quiet", "refs/archive/feat/dry-run-merged")
	cmd.Dir = repoDir
	if err := cmd.Run(); err == nil {
		t.Fatalf("dry-run must NOT create refs/archive/ entry")
	}
}
