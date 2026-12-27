package agentclaim

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func runGitIn(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := testkit.ManagedCommand(t, context.Background(), "git", args...)
	cmd.Dir = dir
	cmd.Env = append(cmd.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com")
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
}

func commitFile(t *testing.T, dir, name string) {
	t.Helper()
	require.NoError(t, fileutil.WriteFile(filepath.Join(dir, name), []byte(name), paths.FilePerm600))
	runGitIn(t, dir, "add", name)
	runGitIn(t, dir, "commit", "-q", "-m", name)
}

// initRepoWithCommit creates a temp git repository on branch with a single commit of file.
func initRepoWithCommit(t *testing.T, branch, file string) string {
	t.Helper()
	dir := t.TempDir()
	runGitIn(t, dir, "init", "-q", "-b", branch)
	commitFile(t, dir, file)
	return dir
}

// TestEnforceTrunkTipFreshness_MasterTrunk_3503 reproduces GH #3503: a repo whose trunk is
// master (no main branch, no remote) must pass the gate from a topic branch.
func TestEnforceTrunkTipFreshness_MasterTrunk_3503(t *testing.T) {
	dir := initRepoWithCommit(t, "master", "a.txt")
	runGitIn(t, dir, "checkout", "-q", "-b", "topic")
	commitFile(t, dir, "b.txt")

	require.NoError(t, enforceTrunkTipFreshness(context.Background(), dir))
}

// TestEnforceTrunkTipFreshness_UnlinkedBranchNamesRefs_3503 proves the gate still fails closed
// on a branch with no shared history and that the error names the ref that was checked.
func TestEnforceTrunkTipFreshness_UnlinkedBranchNamesRefs_3503(t *testing.T) {
	dir := initRepoWithCommit(t, "master", "a.txt")
	runGitIn(t, dir, "checkout", "-q", "--orphan", "orphan")
	commitFile(t, dir, "z.txt")

	err := enforceTrunkTipFreshness(context.Background(), dir)
	require.Error(t, err)
	require.Contains(t, err.Error(), "master")
}

// TestEnforceTrunkTipFreshness_NoTrunkListsCandidates_3503 proves a repo with no recognizable
// trunk fails closed and lists every ref it looked for.
func TestEnforceTrunkTipFreshness_NoTrunkListsCandidates_3503(t *testing.T) {
	dir := initRepoWithCommit(t, "develop", "a.txt")

	err := enforceTrunkTipFreshness(context.Background(), dir)
	require.Error(t, err)
	msg := err.Error()
	for _, want := range []string{"main", "master", "origin/main", "origin/master"} {
		require.True(t, strings.Contains(msg, want), "error must name %q: %s", want, msg)
	}
}

// TestEnforceTrunkTipFreshness_FreshMainOriginAndWorktree_3560 reproduces GH #3560:
// in a newly initialized repo on main with origin/main at the same commit and a linked
// worktree branched from main, claim must succeed even if a tag/ref triggers git stderr warnings.
func TestEnforceTrunkTipFreshness_FreshMainOriginAndWorktree_3560(t *testing.T) {
	dir := initRepoWithCommit(t, "main", "init.txt")
	runGitIn(t, dir, "update-ref", "refs/remotes/origin/main", "HEAD")

	// 1. Directly on main at same commit as origin/main.
	require.NoError(t, enforceTrunkTipFreshness(context.Background(), dir))

	// 2. Linked worktree created from main.
	wt := filepath.Join(t.TempDir(), "wt-task-1")
	runGitIn(t, dir, "worktree", "add", "-q", "-b", "agent/task-1", wt, "main")
	require.NoError(t, enforceTrunkTipFreshness(context.Background(), wt))

	// 3. Ambiguous refname tag 'main' causes git stderr warning on rev-parse main;
	// gitOutput must read stdout only so the warning does not corrupt SHA equality.
	runGitIn(t, dir, "tag", "main")
	require.NoError(t, enforceTrunkTipFreshness(context.Background(), dir))
	require.NoError(t, enforceTrunkTipFreshness(context.Background(), wt))
}

// TestEnforceTrunkTipFreshness_UnbornAndDivergedDiagnostics_3560 proves GH #3560 diagnostics:
// zero-commit repos explain unborn HEAD + how to satisfy it, and diverged branches name
// trunk ref, HEAD ref, commit SHAs, merge-base, and git merge command.
func TestEnforceTrunkTipFreshness_UnbornAndDivergedDiagnostics_3560(t *testing.T) {
	emptyDir := t.TempDir()
	runGitIn(t, emptyDir, "init", "-q", "-b", "main")
	err := enforceTrunkTipFreshness(context.Background(), emptyDir)
	require.Error(t, err)
	require.Contains(t, err.Error(), "no commits yet")
	require.Contains(t, err.Error(), "main")
	require.Contains(t, err.Error(), "initial commit")

	divDir := initRepoWithCommit(t, "main", "base.txt")
	runGitIn(t, divDir, "checkout", "-q", "-b", "feature/diverged")
	commitFile(t, divDir, "feat.txt")
	runGitIn(t, divDir, "checkout", "-q", "main")
	commitFile(t, divDir, "trunk.txt")
	runGitIn(t, divDir, "checkout", "-q", "feature/diverged")

	divErr := enforceTrunkTipFreshness(context.Background(), divDir)
	require.Error(t, divErr)
	msg := divErr.Error()
	for _, want := range []string{"main", "feature/diverged", "merge-base", "git merge main"} {
		require.Contains(t, msg, want)
	}
}
