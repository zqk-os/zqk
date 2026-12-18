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

const (
	wtMergedCleanName = "wt-merged-clean"
	wtUnmergedName    = "wt-unmerged"
	wtMergedDirtyName = "wt-merged-dirty"
	branchMergedClean = "task/merged-clean"
	branchUnmerged    = "task/unmerged"
	branchMergedDirty = "task/merged-dirty"
)

func TestNewPruneCmd_RegisteredOnPlan(t *testing.T) {
	t.Parallel()
	root := NewPlanCmd()
	var found bool
	for _, c := range root.Commands() {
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
	fx := setupPruneWorktreeFixture(t)

	res, err := PrunePlanWorktrees(context.Background(), PlanPruneOptions{
		RepoDir: fx.RepoDir,
		BaseRef: "main",
		DryRun:  true,
	})
	require.NoError(t, err)
	require.NotNil(t, res)
	assert.True(t, res.DryRun)

	require.Len(t, res.WouldPrune, 1, "dry-run must list only the merged+clean worktree")
	assert.Equal(t, fx.MergedCleanEval, res.WouldPrune[0].Path)
	assert.Equal(t, branchMergedClean, res.WouldPrune[0].Branch)

	skipReasons := skippedByPath(res.Skipped)
	assert.Contains(t, skipReasons[fx.UnmergedEval], "unmerged")
	assert.Contains(t, skipReasons[fx.MergedDirtyEval], "dirty")

	assert.DirExists(t, fx.MergedClean)
	assert.DirExists(t, fx.Unmerged)
	assert.DirExists(t, fx.MergedDirty)
}

func TestPrunePlanWorktrees_NeverPrunesDirtyOrUnmerged(t *testing.T) {
	t.Parallel()
	fx := setupPruneWorktreeFixture(t)

	res, err := PrunePlanWorktrees(context.Background(), PlanPruneOptions{
		RepoDir: fx.RepoDir,
		BaseRef: "main",
		DryRun:  false,
	})
	require.NoError(t, err)
	require.Len(t, res.Pruned, 1)
	assert.Equal(t, fx.MergedCleanEval, res.Pruned[0].Path)
	assert.NoDirExists(t, fx.MergedClean)

	assert.DirExists(t, fx.Unmerged, "unmerged worktree must never be pruned")
	assert.DirExists(t, fx.MergedDirty, "dirty worktree must never be pruned")

	skipReasons := skippedByPath(res.Skipped)
	assert.Contains(t, skipReasons[fx.UnmergedEval], "unmerged")
	assert.Contains(t, skipReasons[fx.MergedDirtyEval], "dirty")
}

func TestPruneCmd_DryRunJSON(t *testing.T) {
	fx := setupPruneWorktreeFixture(t)
	t.Chdir(fx.RepoDir)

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
	assert.True(t, strings.HasSuffix(res.WouldPrune[0].Path, wtMergedCleanName))
}

type pruneWorktreeFixture struct {
	RepoDir         string
	MergedClean     string
	MergedCleanEval string
	Unmerged        string
	UnmergedEval    string
	MergedDirty     string
	MergedDirtyEval string
}

func setupPruneWorktreeFixture(t *testing.T) pruneWorktreeFixture {
	t.Helper()
	repoDir, headSHA := setupLocalOnlyRepo(t, "main")
	require.NotEmpty(t, headSHA)

	mergedClean := filepath.Join(t.TempDir(), wtMergedCleanName)
	mustGit(t, repoDir, "worktree", "add", "-b", branchMergedClean, mergedClean, "main")

	unmerged := filepath.Join(t.TempDir(), wtUnmergedName)
	mustGit(t, repoDir, "worktree", "add", "-b", branchUnmerged, unmerged, "main")
	mustGit(t, unmerged, "commit", "--allow-empty", "-m", "unique unmerged work")

	mergedDirty := filepath.Join(t.TempDir(), wtMergedDirtyName)
	mustGit(t, repoDir, "worktree", "add", "-b", branchMergedDirty, mergedDirty, "main")
	require.NoError(t, fileutil.WriteFile(filepath.Join(mergedDirty, "dirty.txt"), []byte("dirt\n"), paths.FilePerm644))

	return pruneWorktreeFixture{
		RepoDir:         repoDir,
		MergedClean:     mergedClean,
		MergedCleanEval: mustEval(t, mergedClean),
		Unmerged:        unmerged,
		UnmergedEval:    mustEval(t, unmerged),
		MergedDirty:     mergedDirty,
		MergedDirtyEval: mustEval(t, mergedDirty),
	}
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
