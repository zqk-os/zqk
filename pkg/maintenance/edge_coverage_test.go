package maintenance

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/execwrap"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func initTempGitRepoForMaintenance(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := execwrap.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
	}
	run("init", "-b", "main")
	run("config", "user.email", "test@zqk.dev")
	run("config", "user.name", "ZQK Test")
	if err := fileutil.WriteFile(filepath.Join(dir, "README.md"), []byte("hello\n"), paths.FilePerm644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	run("add", "README.md")
	run("commit", "-m", "initial")
	return dir
}

func TestMaintenanceGitEdgePaths(t *testing.T) {
	ctx := context.Background()
	logger := logging.GetLoggerFromContext(ctx)
	repoDir := initTempGitRepoForMaintenance(t)
	svc := NewGitMaintenanceService(repoDir)

	// 1. Fake gh CLI on PATH exercises lookupBranchPRState (MERGED vs CLOSED vs OPEN)
	// and asserts gh pr close is NEVER invoked.
	fakeBinDir := t.TempDir()
	ghScript := `#!/bin/sh
if [ "$1" = "pr" ] && [ "$2" = "close" ]; then
  echo "FORBIDDEN: gh pr close must never be called" >&2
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
    feat/merged-pr)
      echo '[{"headRefName":"feat/merged-pr","state":"MERGED"}]'
      ;;
    feat/closed-pr)
      echo '[{"headRefName":"feat/closed-pr","state":"CLOSED"}]'
      ;;
    *)
      echo '[]'
      ;;
  esac
  exit 0
fi
exit 1
`
	if err := fileutil.WriteFile(filepath.Join(fakeBinDir, "gh"), []byte(ghScript), paths.FilePerm700); err != nil {
		t.Fatalf("WriteFile fake gh: %v", err)
	}
	t.Setenv("PATH", fakeBinDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	if st, err := svc.lookupBranchPRState(ctx, "feat/merged-pr"); err != nil || st != prStateMerged {
		t.Fatalf("expected prStateMerged for feat/merged-pr, got %v (err=%v)", st, err)
	}
	if st, err := svc.lookupBranchPRState(ctx, "feat/closed-pr"); err != nil || st != prStateClosedUnmerged {
		t.Fatalf("expected prStateClosedUnmerged for feat/closed-pr, got %v (err=%v)", st, err)
	}

	// 2. hasUniqueDiffs with an integration/* branch present.
	if err := svc.runGit(ctx, "branch", "integration/test-cycle"); err != nil {
		t.Fatalf("create integration branch: %v", err)
	}
	if err := svc.runGit(ctx, "checkout", "-b", "feat/unique"); err != nil {
		t.Fatalf("checkout feat/unique: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(repoDir, "unique.txt"), []byte("unique\n"), paths.FilePerm644); err != nil {
		t.Fatalf("WriteFile unique.txt: %v", err)
	}
	if err := svc.runGit(ctx, "add", "unique.txt"); err != nil {
		t.Fatalf("git add: %v", err)
	}
	if err := svc.runGit(ctx, "commit", "-m", "unique commit"); err != nil {
		t.Fatalf("git commit: %v", err)
	}
	if err := svc.runGit(ctx, "checkout", "main"); err != nil {
		t.Fatalf("git checkout main: %v", err)
	}
	if !svc.hasUniqueDiffs(ctx, "feat/unique") {
		t.Fatalf("expected hasUniqueDiffs=true for feat/unique")
	}

	// 3. cleanupWorktree removes an attached worktree for a target branch.
	wtPath := filepath.Join(t.TempDir(), "wt-stale")
	if err := svc.runGit(ctx, "worktree", "add", "-b", "feat/wt-stale", wtPath, "main"); err != nil {
		t.Fatalf("git worktree add: %v", err)
	}
	svc.cleanupWorktree(ctx, "feat/wt-stale", logger)
	if _, err := fileutil.Stat(wtPath); err == nil {
		t.Fatalf("expected cleanupWorktree to remove %s", wtPath)
	}

	// 4. PruneQuarantinedRefs on non-git directory returns error.
	nonGitSvc := NewGitMaintenanceService(t.TempDir())
	if _, err := nonGitSvc.PruneQuarantinedRefs(ctx, time.Hour); err == nil {
		t.Fatalf("expected PruneQuarantinedRefs error on non-git dir")
	}

	// 5. PruneQuarantinedRefs with canceled context exits early.
	if err := svc.runGit(ctx, "update-ref", "refs/archive/old-branch", "HEAD"); err != nil {
		t.Fatalf("update-ref: %v", err)
	}
	canceledCtx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := svc.PruneQuarantinedRefs(canceledCtx, time.Hour); err == nil {
		t.Fatalf("expected error on canceled context")
	}

	// 6. PruneStaleBranches on non-git dir returns fetch error.
	if _, err := nonGitSvc.PruneStaleBranches(ctx, 24*time.Hour, []string{"main"}); err == nil {
		t.Fatalf("expected PruneStaleBranches fetch error on non-git dir")
	}

	// 7. PruneStaleBranches with a bare origin remote deletes an inactive MERGED PR branch
	// while preserving unmerged branches regardless of age.
	bareDir := filepath.Join(t.TempDir(), "origin.git")
	initBare := execwrap.Command("git", "init", "--bare", bareDir)
	if out, err := initBare.CombinedOutput(); err != nil {
		t.Fatalf("git init --bare: %v\n%s", err, string(out))
	}
	if err := svc.runGit(ctx, "remote", "add", "origin", bareDir); err != nil {
		t.Fatalf("git remote add origin: %v", err)
	}
	if err := svc.runGit(ctx, "push", "-u", "origin", "main"); err != nil {
		t.Fatalf("git push main: %v", err)
	}
	if err := svc.runGit(ctx, "checkout", "-b", "feat/merged-pr"); err != nil {
		t.Fatalf("checkout feat/merged-pr: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(repoDir, "merged.txt"), []byte("merged\n"), paths.FilePerm644); err != nil {
		t.Fatalf("WriteFile merged.txt: %v", err)
	}
	if err := svc.runGit(ctx, "add", "merged.txt"); err != nil {
		t.Fatalf("git add merged.txt: %v", err)
	}
	oldCommit := execwrap.Command("git", "commit", "-m", "merged commit")
	oldCommit.Dir = repoDir
	oldCommit.Env = append(os.Environ(), "GIT_AUTHOR_DATE=2020-01-01T00:00:00Z", "GIT_COMMITTER_DATE=2020-01-01T00:00:00Z")
	if out, err := oldCommit.CombinedOutput(); err != nil {
		t.Fatalf("old commit: %v\n%s", err, string(out))
	}
	if err := svc.runGit(ctx, "push", "-u", "origin", "feat/merged-pr"); err != nil {
		t.Fatalf("push feat/merged-pr: %v", err)
	}
	if err := svc.runGit(ctx, "checkout", "main"); err != nil {
		t.Fatalf("checkout main: %v", err)
	}
	deleted, err := svc.PruneStaleBranches(ctx, 24*time.Hour, []string{"main"})
	if err != nil {
		t.Fatalf("PruneStaleBranches: %v", err)
	}
	if deleted != 1 {
		t.Fatalf("expected 1 merged PR branch pruned, got %d", deleted)
	}
}
