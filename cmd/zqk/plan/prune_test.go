package plan

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestNewPruneCmd_RegisteredOnPlan(t *testing.T) {
	t.Parallel()
	root := NewPlanCmd()
	prune := root.Commands()
	var found bool
	for _, c := range prune {
		if c.Name() == "prune" {
			found = true
			assert.NotNil(t, c.Flags().Lookup("dry-run"), "prune must expose --dry-run")
			assert.NotNil(t, c.Flags().Lookup("base"), "prune must expose --base")
			break
		}
	}
	require.True(t, found, "zqk plan must register prune subcommand")
}

func TestPrunePlanWorktrees_DryRunListsOnlyMergedClean(t *testing.T) {
	t.Parallel()
	repoDir := setupPruneFixtureRepo(t)

	mergedClean := filepath.Join(t.TempDir(), "wt-merged-clean")
	mustGit(t, repoDir, "worktree", "add", "-b", "task/merged-clean", mergedClean, "main")
	// Already merged into main (branched from tip with no unique commits).

	unmerged := filepath.Join(t.TempDir(), "wt-unmerged")
	mustGit(t, repoDir, "worktree", "add", "-b", "task/unmerged", unmerged, "main")
	mustGit(t, unmerged, "commit", "--allow-empty", "-m", "unique unmerged work")

	mergedDirty := filepath.Join(t.TempDir(), "wt-merged-dirty")
	mustGit(t, repoDir, "worktree", "add", "-b", "task/merged-dirty", mergedDirty, "main")
	require.NoError(t, fileutil.WriteFile(filepath.Join(mergedDirty, "dirty.txt"), []byte("dirt\n"), paths.FilePerm644))

	res, err := PrunePlanWorktrees(context.Background(), PlanPruneOptions{
		RepoDir: repoDir,
		BaseRef: "main",
		DryRun:  true,
	})
	require.NoError(t, err)
	require.NotNil(t, res)
	assert.True(t, res.DryRun)

	require.Len(t, res.WouldPrune, 1, "dry-run must list only the merged+clean worktree")
	assert.Equal(t, mustEval(t, mergedClean), res.WouldPrune[0].Path)
	assert.Equal(t, "task/merged-clean", res.WouldPrune[0].Branch)

	skipReasons := skippedByPath(res.Skipped)
	assert.Contains(t, skipReasons[mustEval(t, unmerged)], "unmerged")
	assert.Contains(t, skipReasons[mustEval(t, mergedDirty)], "dirty")

	// Dry-run must not remove any worktree.
	assert.DirExists(t, mergedClean)
	assert.DirExists(t, unmerged)
	assert.DirExists(t, mergedDirty)
}

func TestPrunePlanWorktrees_NeverPrunesDirtyOrUnmerged(t *testing.T) {
	t.Parallel()
	repoDir := setupPruneFixtureRepo(t)

	mergedClean := filepath.Join(t.TempDir(), "wt-merged-clean")
	mustGit(t, repoDir, "worktree", "add", "-b", "task/merged-clean", mergedClean, "main")
	mergedCleanEval := mustEval(t, mergedClean)

	unmerged := filepath.Join(t.TempDir(), "wt-unmerged")
	mustGit(t, repoDir, "worktree", "add", "-b", "task/unmerged", unmerged, "main")
	mustGit(t, unmerged, "commit", "--allow-empty", "-m", "unique unmerged work")
	unmergedEval := mustEval(t, unmerged)

	mergedDirty := filepath.Join(t.TempDir(), "wt-merged-dirty")
	mustGit(t, repoDir, "worktree", "add", "-b", "task/merged-dirty", mergedDirty, "main")
	require.NoError(t, fileutil.WriteFile(filepath.Join(mergedDirty, "dirty.txt"), []byte("dirt\n"), paths.FilePerm644))
	mergedDirtyEval := mustEval(t, mergedDirty)

	res, err := PrunePlanWorktrees(context.Background(), PlanPruneOptions{
		RepoDir: repoDir,
		BaseRef: "main",
		DryRun:  false,
	})
	require.NoError(t, err)
	require.Len(t, res.Pruned, 1)
	assert.Equal(t, mergedCleanEval, res.Pruned[0].Path)
	assert.NoDirExists(t, mergedClean)

	assert.DirExists(t, unmerged, "unmerged worktree must never be pruned")
	assert.DirExists(t, mergedDirty, "dirty worktree must never be pruned")

	skipReasons := skippedByPath(res.Skipped)
	assert.Contains(t, skipReasons[unmergedEval], "unmerged")
	assert.Contains(t, skipReasons[mergedDirtyEval], "dirty")
}

func TestPruneCmd_DryRunJSON(t *testing.T) {
	repoDir := setupPruneFixtureRepo(t)
	mergedClean := filepath.Join(t.TempDir(), "wt-merged-clean")
	mustGit(t, repoDir, "worktree", "add", "-b", "task/merged-clean", mergedClean, "main")
	t.Chdir(repoDir)

	cmd := NewPruneCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &out))
	cmd.SetArgs([]string{"--dry-run", "--base", "main", "--format", "json"})
	require.NoError(t, cmd.Execute(), "output: %s", out.String())

	var res PlanPruneResult
	require.NoError(t, json.Unmarshal(out.Bytes(), &res), "stdout=%s", out.String())
	assert.True(t, res.DryRun)
	require.NotEmpty(t, res.WouldPrune)
	assert.True(t, strings.HasSuffix(res.WouldPrune[0].Path, "wt-merged-clean"))
}

func setupPruneFixtureRepo(t *testing.T) string {
	t.Helper()
	repoDir, _ := setupLocalOnlyRepo(t, "main")
	return repoDir
}

func mustEval(t *testing.T, p string) string {
	t.Helper()
	abs, err := filepath.Abs(p)
	require.NoError(t, err)
	eval, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return abs
	}
	return eval
}

func skippedByPath(skipped []PlanPruneSkipped) map[string]string {
	out := make(map[string]string, len(skipped))
	for _, s := range skipped {
		out[s.Path] = s.Reason
	}
	return out
}
