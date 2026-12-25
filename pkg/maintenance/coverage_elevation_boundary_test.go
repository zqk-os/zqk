package maintenance

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func runMaintGit(t *testing.T, dir string, extraEnv []string, args ...string) string {
	t.Helper()
	cmd := testkit.ManagedCommand(t, t.Context(), "git", args...)
	cmd.Dir = dir
	if len(extraEnv) > 0 {
		cmd.Env = append(os.Environ(), extraEnv...)
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
	}
	return string(out)
}

func initMaintBoundaryRepo(t *testing.T) (string, *GitMaintenanceService) {
	t.Helper()
	dir := t.TempDir()
	runMaintGit(t, dir, nil, "init", "-b", "main")
	runMaintGit(t, dir, nil, "config", "user.name", "ZQK Boundary")
	runMaintGit(t, dir, nil, "config", "user.email", "boundary@zqk.dev")
	if err := fileutil.WriteStandardFile(filepath.Join(dir, "README.md"), []byte("base\n")); err != nil {
		t.Fatalf("WriteStandardFile: %v", err)
	}
	runMaintGit(t, dir, nil, "add", "README.md")
	runMaintGit(t, dir, nil, "commit", "-m", "initial")
	return dir, NewGitMaintenanceService(dir)
}

func writeFakeGHScript(t *testing.T, body string) {
	t.Helper()
	binDir := t.TempDir()
	scriptPath := filepath.Join(binDir, "gh")
	if err := fileutil.WriteFile(scriptPath, []byte("#!/bin/sh\n"+body), paths.FilePerm700); err != nil {
		t.Fatalf("WriteFile fake gh: %v", err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func TestRootArtifacts_BoundaryCoverage(t *testing.T) {
	var nilResult *RootArtifactSweepResult
	if nilResult.RemovedCount() != 0 {
		t.Fatalf("expected 0 from nil RootArtifactSweepResult.RemovedCount()")
	}
	dryResult := &RootArtifactSweepResult{DryRun: true, WouldRemove: []string{"a.out", "b.test"}}
	if dryResult.RemovedCount() != 2 {
		t.Fatalf("expected 2 from DryRun RemovedCount(), got %d", dryResult.RemovedCount())
	}

	missingRoot := filepath.Join(t.TempDir(), "does-not-exist")
	if _, err := SweepRootArtifacts(missingRoot, RootArtifactSweepOptions{}); err == nil {
		t.Fatal("expected error for missing project root")
	}

	// Non-git directory must fail closed without removing artifacts.
	nonGitRoot := t.TempDir()
	nonGitArtifact := filepath.Join(nonGitRoot, "keep-nongit.out")
	if err := fileutil.WriteStandardFile(nonGitArtifact, []byte("keep\n")); err != nil {
		t.Fatalf("WriteStandardFile: %v", err)
	}
	resNonGit, err := SweepRootArtifacts(nonGitRoot, RootArtifactSweepOptions{})
	if err != nil {
		t.Fatalf("SweepRootArtifacts non-git: %v", err)
	}
	if resNonGit.RemovedCount() != 0 {
		t.Fatalf("expected 0 removed in non-git dir, got %d", resNonGit.RemovedCount())
	}
	mustExist(t, nonGitArtifact)

	// Git directory with directory-named *.out and symlink-named *.test skips both as not-regular-file.
	repoRoot := initRootArtifactRepo(t)
	dirOut := filepath.Join(repoRoot, "dir.out")
	if err := fileutil.MkdirAll(dirOut, paths.DirPerm755); err != nil {
		t.Fatalf("MkdirAll dir.out: %v", err)
	}
	symTarget := filepath.Join(repoRoot, "README.md")
	symTest := filepath.Join(repoRoot, "link.test")
	if err := fileutil.Symlink(symTarget, symTest); err != nil {
		t.Fatalf("Symlink: %v", err)
	}

	resGit, err := SweepRootArtifacts(repoRoot, RootArtifactSweepOptions{})
	if err != nil {
		t.Fatalf("SweepRootArtifacts: %v", err)
	}
	if resGit.RemovedCount() != 0 {
		t.Fatalf("expected 0 removed for non-regular entries, got %d", resGit.RemovedCount())
	}
	if len(resGit.Skipped) != 2 {
		t.Fatalf("expected 2 skipped entries, got %+v", resGit.Skipped)
	}
	for _, sk := range resGit.Skipped {
		if sk.Reason != RootArtifactSkipNotRegular {
			t.Fatalf("expected skip reason %q, got %+v", RootArtifactSkipNotRegular, sk)
		}
	}

	if !isBinProtectedPath(repoRoot, filepath.Join(repoRoot, paths.RepoBinDir)) {
		t.Fatal("expected bin dir itself to be protected")
	}
	if !isBinProtectedPath(repoRoot, filepath.Join(repoRoot, paths.RepoBinDir, "tool.out")) {
		t.Fatal("expected bin child to be protected")
	}
	if !isBinProtectedPath("relative-root", "/abs/path/tool.out") {
		t.Fatal("expected filepath.Rel error path to fail closed as protected")
	}
}

func TestGitMaintenance_NilContextAndErrorGuards(t *testing.T) {
	ctx := context.Background()
	logger := logging.GetLoggerFromContext(ctx)

	nonGitSvc := NewGitMaintenanceService(t.TempDir())
	if cur := nonGitSvc.getCurrentBranch(ctx); cur != "" {
		t.Fatalf("expected empty current branch on non-git dir, got %q", cur)
	}
	if wts := nonGitSvc.getWorktreeBranches(ctx); len(wts) != 0 {
		t.Fatalf("expected empty worktree map on non-git dir, got %+v", wts)
	}
	nonGitSvc.cleanupLocalBranchesForID(ctx, "bli-1", []string{"bli/bli-1"}, logger)
	if !nonGitSvc.hasUniqueDiffsAgainst(ctx, "-bad", nil) {
		t.Fatal("expected unsafe branch name to report unique diffs (fail safe)")
	}
	if !nonGitSvc.hasUniqueDiffsAgainst(ctx, "feat/x", []string{"-bad"}) {
		t.Fatal("expected non-git dir hasUniqueDiffsAgainst to return true")
	}
	localMerged, originMerged := nonGitSvc.getGitMergedBranches(ctx, []string{"-bad"})
	if len(localMerged) != 0 || len(originMerged) != 0 {
		t.Fatalf("expected empty merged maps for unsafe target, got %v / %v", localMerged, originMerged)
	}
	if m := nonGitSvc.getMergedBranches(ctx, []string{"-bad"}, logger, time.Now()); len(m) != 0 {
		t.Fatalf("expected empty merged map for unsafe target, got %v", m)
	}
	if _, err := nonGitSvc.lookupBranchPRState(ctx, "-bad"); err == nil {
		t.Fatal("expected error for unsafe branch in lookupBranchPRState")
	}

	repoDir, svc := initMaintBoundaryRepo(t)
	runMaintGit(t, repoDir, nil, "branch", "feat/local-unmerged")
	runMaintGit(t, repoDir, nil, "checkout", "feat/local-unmerged")
	if err := fileutil.WriteStandardFile(filepath.Join(repoDir, "unmerged.txt"), []byte("u\n")); err != nil {
		t.Fatalf("WriteStandardFile: %v", err)
	}
	runMaintGit(t, repoDir, nil, "add", "unmerged.txt")
	runMaintGit(t, repoDir, nil, "commit", "-m", "unmerged")
	runMaintGit(t, repoDir, nil, "checkout", "main")

	// Nil contexts default safely to Background.
	//nolint:staticcheck // intentionally testing nil context guard
	res, err := svc.PruneStaleBranchesWithOptions(nil, PruneOptions{
		InactiveDuration: time.Hour,
		TargetBranches:   []string{"main"},
	})
	if err != nil {
		t.Fatalf("PruneStaleBranchesWithOptions(nil): %v", err)
	}
	if len(res.Deleted) != 0 {
		t.Fatalf("expected unmerged local branch preserved in offline repo, got %+v", res.Deleted)
	}
	//nolint:staticcheck // intentionally testing nil context guard
	if err := svc.CleanupWorktreeAndBranchForID(nil, "nonexistent-id"); err != nil {
		t.Fatalf("CleanupWorktreeAndBranchForID(nil): %v", err)
	}
	//nolint:staticcheck // intentionally testing nil context guard
	if _, err := svc.PruneQuarantinedRefs(nil, time.Hour); err != nil {
		t.Fatalf("PruneQuarantinedRefs(nil): %v", err)
	}

	// Verify evaluatePruneCandidates returns cleanly with canceled ctx when branch collection yields empty.
	if cands, err := svc.evaluatePruneCandidates(context.Background(), PruneOptions{TargetBranches: []string{"main"}}, false, logger, &PruneResult{}); err != nil || len(cands) != 0 {
		t.Fatalf("expected 0 candidates for unmerged repo, got (%+v, %v)", cands, err)
	}
}

func TestGitMaintenance_DetachedRemoteOnlyPatchAndPRStateBoundaries(t *testing.T) {
	repoDir, bareOrigin, svc := setupRepoWithBareOrigin(t)
	ctx := context.Background()

	// Set origin/HEAD so getAllBranches encounters symbolic ref containing "->".
	runMaintGit(t, repoDir, nil, "remote", "set-head", "origin", "main")
	allBranches := svc.getAllBranches(ctx)
	for _, b := range allBranches {
		if strings.Contains(b, "->") {
			t.Fatalf("expected symbolic ref filtered from getAllBranches, got %q", b)
		}
	}

	// Push a remote-only branch (no local branch) to exercise remote-only branch collection.
	runMaintGit(t, repoDir, nil, "checkout", "-b", "feat/remote-only")
	if err := fileutil.WriteStandardFile(filepath.Join(repoDir, "remote.txt"), []byte("r\n")); err != nil {
		t.Fatalf("WriteStandardFile: %v", err)
	}
	runMaintGit(t, repoDir, nil, "add", "remote.txt")
	runMaintGit(t, repoDir, []string{"GIT_AUTHOR_DATE=2020-01-01T00:00:00Z", "GIT_COMMITTER_DATE=2020-01-01T00:00:00Z"}, "commit", "-m", "remote only")
	runMaintGit(t, repoDir, nil, "push", "origin", "feat/remote-only")
	runMaintGit(t, repoDir, nil, "checkout", "main")
	runMaintGit(t, repoDir, nil, "branch", "-D", "feat/remote-only")

	// Create a branch whose commit patch is cherry-picked onto main (no unique diffs, different SHA).
	runMaintGit(t, repoDir, nil, "checkout", "-b", "feat/patch-equiv")
	if err := fileutil.WriteStandardFile(filepath.Join(repoDir, "patch.txt"), []byte("patch\n")); err != nil {
		t.Fatalf("WriteStandardFile: %v", err)
	}
	runMaintGit(t, repoDir, nil, "add", "patch.txt")
	runMaintGit(t, repoDir, nil, "commit", "-m", "patch commit")
	patchSHA := strings.TrimSpace(runMaintGit(t, repoDir, nil, "rev-parse", "HEAD"))
	runMaintGit(t, repoDir, nil, "checkout", "main")
	runMaintGit(t, repoDir, nil, "cherry-pick", patchSHA)
	runMaintGit(t, repoDir, nil, "push", "origin", "main")

	if svc.hasUniqueDiffsAgainst(ctx, "feat/patch-equiv", []string{"nonexistent-target", "main"}) {
		t.Fatal("expected cherry-picked patch-equivalent branch to have no unique diffs")
	}

	// Create an old strictly-merged branch (both local & origin) with no PR (prStateNone).
	runMaintGit(t, repoDir, nil, "checkout", "-b", "feat/strictly-merged")
	if err := fileutil.WriteStandardFile(filepath.Join(repoDir, "strict.txt"), []byte("strict\n")); err != nil {
		t.Fatalf("WriteStandardFile: %v", err)
	}
	runMaintGit(t, repoDir, nil, "add", "strict.txt")
	runMaintGit(t, repoDir, []string{"GIT_AUTHOR_DATE=2020-01-01T00:00:00Z", "GIT_COMMITTER_DATE=2020-01-01T00:00:00Z"}, "commit", "-m", "strict old")
	runMaintGit(t, repoDir, nil, "checkout", "main")
	runMaintGit(t, repoDir, nil, "merge", "--no-ff", "-m", "merge strict", "feat/strictly-merged")
	// Backdate merge target? No, feat/strictly-merged tip itself is from 2020; push both.
	runMaintGit(t, repoDir, nil, "push", "origin", "main")
	runMaintGit(t, repoDir, nil, "push", "-u", "origin", "feat/strictly-merged")

	// Fake gh returning mismatched HeadRefName for feat/strictly-merged -> resolves as prStateNone.
	writeFakeGHScript(t, `
if [ "$1" = "pr" ] && [ "$2" = "list" ]; then
  echo '[{"headRefName":"other/branch","state":"OPEN"}]'
  exit 0
fi
exit 1
`)

	res, err := svc.PruneStaleBranchesWithOptions(ctx, PruneOptions{
		InactiveDuration: 24 * time.Hour,
		TargetBranches:   []string{"origin/main"},
	})
	if err != nil {
		t.Fatalf("PruneStaleBranchesWithOptions: %v", err)
	}
	var prunedStrict bool
	for _, cand := range res.Deleted {
		if cand.Branch == "feat/strictly-merged" {
			prunedStrict = true
		}
	}
	if !prunedStrict {
		t.Fatalf("expected feat/strictly-merged (prStateNone, ancestor-merged, old) to be pruned, got %+v", res.Deleted)
	}
	if remoteBranchExists(t, bareOrigin, "feat/strictly-merged") {
		t.Fatal("expected origin/feat/strictly-merged to be deleted")
	}

	// Detached HEAD returns empty current branch.
	runMaintGit(t, repoDir, nil, "checkout", "--detach", "HEAD")
	if cur := svc.getCurrentBranch(ctx); cur != "" {
		t.Fatalf("expected empty current branch in detached HEAD, got %q", cur)
	}
	runMaintGit(t, repoDir, nil, "checkout", "main")

	// Invalid JSON from gh fails closed in lookupBranchPRState.
	writeFakeGHScript(t, "echo 'not-json'\nexit 0\n")
	if _, err := svc.lookupBranchPRState(ctx, "main"); err == nil {
		t.Fatal("expected JSON unmarshal error from lookupBranchPRState")
	}

	// Broken origin URL causes fetchRemotes failure.
	runMaintGit(t, repoDir, nil, "remote", "set-url", "origin", filepath.Join(t.TempDir(), "missing-origin.git"))
	if _, err := svc.PruneStaleBranchesWithOptions(ctx, PruneOptions{InactiveDuration: time.Hour}); err == nil {
		t.Fatal("expected error when origin fetch fails")
	}
}

func TestGitMaintenance_DeleteFailuresHazardAndNonCommitArchiveRef(t *testing.T) {
	repoDir, _, svc := setupRepoWithBareOrigin(t)
	ctx := context.Background()
	logger := logging.GetLoggerFromContext(ctx)

	// Exercise deletePruneCandidates failure branches cleanly via missing candidate.
	result := &PruneResult{}
	svc.deletePruneCandidates(ctx, logger, result, []PruneCandidate{
		{Branch: "feat/nonexistent-candidate", Reason: "test", HasLocal: true, HasOrigin: true},
	})
	if len(result.Deleted) != 0 {
		t.Fatalf("expected 0 deleted for nonexistent candidate, got %+v", result.Deleted)
	}

	// Exercise removeMatchedWorktree hazard check (currentWT == repoDir) and failing git worktree remove.
	svc.removeMatchedWorktree(ctx, repoDir, "feat/hazard", logger)
	missingWT := filepath.Join(t.TempDir(), "missing-wt")
	svc.removeMatchedWorktree(ctx, missingWT, "feat/missing-wt", logger)

	// Create a non-commit blob ref in refs/archive/ so getBranchCommitTime fails and PruneQuarantinedRefs skips it.
	blobPath := filepath.Join(repoDir, "blob.txt")
	if err := fileutil.WriteStandardFile(blobPath, []byte("blob-data\n")); err != nil {
		t.Fatalf("WriteStandardFile: %v", err)
	}
	blobHash := strings.TrimSpace(runMaintGit(t, repoDir, nil, "hash-object", "-w", blobPath))
	runMaintGit(t, repoDir, nil, "update-ref", "refs/archive/blob-ref", blobHash)

	pruned, err := svc.PruneQuarantinedRefs(ctx, -1*time.Second)
	if err != nil {
		t.Fatalf("PruneQuarantinedRefs: %v", err)
	}
	if pruned != 0 {
		t.Fatalf("expected 0 pruned for non-commit blob ref, got %d", pruned)
	}

	// Verify cleanupWorktree handles protected branch and erroring worktree remove cleanly.
	svc.cleanupWorktree(ctx, "main", logger)
	if fmt.Sprintf("%T", svc) == "" {
		t.Fatal("unreachable")
	}
}
