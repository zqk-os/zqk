package plan

import (
	"bytes"
	"context"
	"path/filepath"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/daemon/singleton"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func executePlanCmdForBoundaryTest(cmd *cobra.Command, args ...string) (string, error) {
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetErr(&buf)
	cmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &buf))
	cmd.SetArgs(args)
	err := cmd.Execute()
	return buf.String(), err
}

func setupIsolatedLocalMainRepo(t *testing.T) string {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	repoDir, headSHA := setupLocalOnlyRepo(t, "main")
	require.NotEmpty(t, headSHA)
	return repoDir
}

func setupIsolatedPruneFixtureInCWD(t *testing.T) pruneWorktreeFixture {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	fx := setupPruneWorktreeFixture(t)
	t.Chdir(fx.RepoDir)
	return fx
}

func TestPlanBranchCmd_ErrorAndTextOutputBoundaries(t *testing.T) {
	repoDir := setupIsolatedLocalMainRepo(t)

	// ResolveProjectRoot hit when ZQK_PROJECT_ROOT is set.
	t.Setenv(zqkenv.ProjectRoot().Name(), repoDir)
	resolved, err := resolvePlanRepoDir()
	require.NoError(t, err)
	assert.Equal(t, repoDir, resolved)

	// Missing plan ID argument in RunE directly.
	branchCmd := NewBranchCmd()
	err = branchCmd.RunE(branchCmd, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "plan ID argument is required")

	// Missing flags on a bare cobra command hits FlagBag error branch.
	err = branchCmd.RunE(&cobra.Command{Use: "branch"}, []string{"PRI-BARE-001"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "flag")

	// ProvisionPlanBranch failure propagated by NewBranchCmd.
	_, err = executePlanCmdForBoundaryTest(NewBranchCmd(), "PRI-ERR-001", "--base", "refs/heads/does-not-exist", "--no-fetch")
	require.Error(t, err)

	// Default formatted output when --format is unset.
	txtOut, err := executePlanCmdForBoundaryTest(NewBranchCmd(), "PRI-TXT-001", "--dry-run", "--base", "main", "--no-fetch")
	require.NoError(t, err)
	assert.Contains(t, txtOut, "integration/PRI-TXT-001")
	assert.Contains(t, txtOut, "dry_run_create")
}

func TestProvisionPlanBranch_NilContextDefaultDirAndFetchFailure(t *testing.T) {
	repoDir := setupIsolatedLocalMainRepo(t)
	t.Chdir(repoDir)

	// Nil context and empty RepoDir fall back to context.Background() and cwd.
	var nilCtx context.Context
	res, err := ProvisionPlanBranch(nilCtx, PlanBranchOptions{
		PlanID:  "PRI-NILCTX-001",
		BaseRef: "main",
		DryRun:  true,
		NoFetch: true,
	})
	require.NoError(t, err)
	assert.Equal(t, "dry_run_create", res.Action)

	// Fetch failure against an unreachable remote URL.
	badRemotePath := filepath.Join(t.TempDir(), "missing-bare-origin")
	mustGit(t, repoDir, "remote", "add", "origin", badRemotePath)
	_, err = ProvisionPlanBranch(context.Background(), PlanBranchOptions{
		PlanID:  "PRI-FETCHFAIL-001",
		BaseRef: "origin/main",
		RepoDir: repoDir,
		DryRun:  false,
		NoFetch: false,
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to fetch origin/main")
}

func TestPlanBranch_ValidationAndGitFailureBoundaries(t *testing.T) {
	repoDir := setupIsolatedLocalMainRepo(t)
	ctx := context.Background()

	// Empty base ref and punctuation-only plan ID producing empty branch name.
	require.Error(t, validateBaseRef(""))
	err := validatePlanIDForBranch("---")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "empty branch name")

	// gitDiffDetectsZQKChanges returns false when git diff exits non-1 (bad ref).
	assert.False(t, gitDiffDetectsZQKChanges(ctx, repoDir, "refs/heads/nonexistent-diff-target"))

	// provisionPlanRefOnly failure on invalid base ref.
	_, err = provisionPlanRefOnly(ctx, repoDir, "integration/PRI-BADREF", "refs/heads/missing-base", false, false, &PlanBranchResult{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to create branch ref")

	// provisionPlanWorktree failures when worktree path collides with an existing regular file.
	blockingFile := filepath.Join(t.TempDir(), "not-a-dir")
	require.NoError(t, fileutil.WriteStandardFile(blockingFile, []byte("blocker\n")))
	_, err = provisionPlanWorktree(ctx, repoDir, "main", "main", blockingFile, true, false, &PlanBranchResult{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to add worktree")

	_, err = provisionPlanWorktree(ctx, repoDir, "integration/PRI-WTFAIL", "main", blockingFile, false, false, &PlanBranchResult{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to add worktree")

	// provisionPlanCheckout failures for nonexistent existing branch and nonexistent base ref.
	_, err = provisionPlanCheckout(ctx, repoDir, "integration/does-not-exist", "main", true, false, true, &PlanBranchResult{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to checkout existing branch")

	_, err = provisionPlanCheckout(ctx, repoDir, "integration/PRI-COFAIL", "refs/heads/missing-base", false, false, true, &PlanBranchResult{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to create and checkout branch")
}

func TestDetectTrunkBaseRef_OriginHeadSymbolicAndDirect(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	ctx := context.Background()

	// 1. Symbolic refs/remotes/origin/HEAD pointing to origin/main.
	repoSym, _, symOriginSHA := setupTempGitRepoWithOrigin(t)
	require.NotEmpty(t, symOriginSHA)
	mustGit(t, repoSym, "remote", "set-head", "origin", "main")
	ref, err := detectTrunkBaseRef(ctx, repoSym)
	require.NoError(t, err)
	assert.Equal(t, "origin/main", ref)

	// 2. Direct (non-symbolic) refs/remotes/origin/HEAD falls through to origin/HEAD resolution.
	repoDirect, _, directOriginSHA := setupTempGitRepoWithOrigin(t)
	require.NotEmpty(t, directOriginSHA)
	headSHA := mustGit(t, repoDirect, "rev-parse", "HEAD")
	mustGit(t, repoDirect, "update-ref", "--no-deref", "refs/remotes/origin/HEAD", headSHA[:len(headSHA)-1])
	ref, err = detectTrunkBaseRef(ctx, repoDirect)
	require.NoError(t, err)
	assert.Equal(t, "origin/HEAD", ref)
}

func TestDetectRunningProjectDaemons_ActiveSingletonLock(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	repoDir := t.TempDir()

	release, err := singleton.Guard(repoDir, "overseer")
	require.NoError(t, err)
	defer release()

	running := detectRunningProjectDaemons(repoDir)
	require.NotEmpty(t, running)
	assert.Contains(t, running[0], "overseer")
}

func TestPlanPruneCmd_ErrorAndTextOutputBoundaries(t *testing.T) {
	fx := setupIsolatedPruneFixtureInCWD(t)
	t.Setenv(zqkenv.ProjectRoot().Name(), fx.RepoDir)

	// Bare command missing flags hits FlagBag error branch.
	err := runPlanPrune(&cobra.Command{Use: "prune"}, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "read plan prune flags")

	// PrunePlanWorktrees error propagated through NewPruneCmd.
	_, err = executePlanCmdForBoundaryTest(NewPruneCmd(), "--base", "refs/heads/nonexistent-prune-base")
	require.Error(t, err)

	// Default formatted output when --format is unset.
	txtOut, err := executePlanCmdForBoundaryTest(NewPruneCmd(), "--dry-run", "--base", "main")
	require.NoError(t, err)
	assert.Contains(t, txtOut, "base_ref: main")
	assert.Contains(t, txtOut, "would_prune")
}

func TestPrunePlanWorktrees_ContextBaseRefAndListBoundaries(t *testing.T) {
	fx := setupIsolatedPruneFixtureInCWD(t)

	// Nil context + empty RepoDir + empty BaseRef auto-detects cwd and trunk ref.
	var nilCtx context.Context
	res, err := PrunePlanWorktrees(nilCtx, PlanPruneOptions{DryRun: true})
	require.NoError(t, err)
	assert.Equal(t, "main", res.BaseRef)

	// Empty BaseRef in non-git directory fails detectTrunkBaseRef.
	_, err = PrunePlanWorktrees(context.Background(), PlanPruneOptions{RepoDir: t.TempDir()})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "could not auto-detect trunk base ref")

	// Invalid --base flag injection rejected by validateBaseRef.
	_, err = PrunePlanWorktrees(context.Background(), PlanPruneOptions{
		RepoDir: fx.RepoDir,
		BaseRef: "--upload-pack=evil",
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "invalid base ref")

	// Nonexistent base ref fails resolveGitCommit.
	_, err = PrunePlanWorktrees(context.Background(), PlanPruneOptions{
		RepoDir: fx.RepoDir,
		BaseRef: "refs/heads/missing-ref",
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "could not be resolved")

	// listLinkedAgentWorktrees in non-git directory fails.
	_, err = listLinkedAgentWorktrees(context.Background(), t.TempDir())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "git worktree list failed")
}

func TestPrunePlanWorktrees_DetachedLockedAndBrokenWorktreeBoundaries(t *testing.T) {
	repoDir := setupIsolatedLocalMainRepo(t)

	// Detached HEAD worktree is parsed and skipped with skipReasonDetached.
	wtDetached := filepath.Join(t.TempDir(), "wt-detached")
	mustGit(t, repoDir, "worktree", "add", "--detach", wtDetached, "main")
	res, err := PrunePlanWorktrees(context.Background(), PlanPruneOptions{
		RepoDir: repoDir,
		BaseRef: "main",
		DryRun:  true,
	})
	require.NoError(t, err)
	skipMap := skippedByPath(res.Skipped)
	assert.Equal(t, skipReasonDetached, skipMap[mustEval(t, wtDetached)])

	// Locked clean merged worktree causes `git worktree remove` to fail.
	wtLocked := filepath.Join(t.TempDir(), "wt-locked")
	mustGit(t, repoDir, "worktree", "add", "-b", "task/locked", wtLocked, "main")
	mustGit(t, repoDir, "worktree", "lock", wtLocked)
	_, err = PrunePlanWorktrees(context.Background(), PlanPruneOptions{
		RepoDir: repoDir,
		BaseRef: "main",
		DryRun:  false,
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to remove worktree")
	mustGit(t, repoDir, "worktree", "unlock", wtLocked)

	// Corrupting a linked worktree's .git pointer keeps it recognized as a linked worktree while failing git status.
	wtBroken := filepath.Join(t.TempDir(), "wt-broken")
	mustGit(t, repoDir, "worktree", "add", "-b", "task/broken", wtBroken, "main")
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(wtBroken, ".git"), []byte("gitdir: /nonexistent/worktrees/broken\n")))
	_, err = PrunePlanWorktrees(context.Background(), PlanPruneOptions{
		RepoDir: repoDir,
		BaseRef: "main",
		DryRun:  true,
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "git status")
}

func TestEvaluateWorktreeForPrune_HelperBoundaries(t *testing.T) {
	repoDir := setupIsolatedLocalMainRepo(t)
	ctx := context.Background()

	// Non-agent external directory is skipped with skipReasonPrimary.
	externalDir := t.TempDir()
	cand, skip, err := evaluateWorktreeForPrune(ctx, repoDir, "main", listedWorktree{
		Path:   externalDir,
		Branch: "task/non-agent",
	})
	require.NoError(t, err)
	assert.Nil(t, cand)
	require.NotNil(t, skip)
	assert.Equal(t, skipReasonPrimary, skip.Reason)

	// Empty wt.Head resolves HEAD dynamically for a clean merged worktree.
	wtClean := filepath.Join(t.TempDir(), "wt-empty-head")
	mustGit(t, repoDir, "worktree", "add", "-b", "task/empty-head", wtClean, "main")
	cand, skip, err = evaluateWorktreeForPrune(ctx, repoDir, "main", listedWorktree{
		Path:   wtClean,
		Branch: "task/empty-head",
		Head:   "",
	})
	require.NoError(t, err)
	assert.Nil(t, skip)
	require.NotNil(t, cand)
	assert.NotEmpty(t, cand.Head)

	// Invalid commit SHA triggers non-1 exit code error from commitIsAncestor.
	_, _, err = evaluateWorktreeForPrune(ctx, repoDir, "main", listedWorktree{
		Path:   wtClean,
		Branch: "task/empty-head",
		Head:   "0000000000000000000000000000000000000000",
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "merge-base --is-ancestor")

	// Orphan branch worktree with empty wt.Head fails resolveGitCommit(HEAD).
	wtOrphan := filepath.Join(t.TempDir(), "wt-orphan")
	mustGit(t, repoDir, "worktree", "add", "--orphan", "-b", "task/orphan", wtOrphan)
	_, _, err = evaluateWorktreeForPrune(ctx, repoDir, "main", listedWorktree{
		Path:   wtOrphan,
		Branch: "task/orphan",
		Head:   "",
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "resolve HEAD for worktree")
	assert.True(t, paths.IsAgentWorktreePath(wtOrphan))
}
