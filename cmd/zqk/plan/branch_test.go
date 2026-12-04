package plan

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/execwrap"
)

func setupTempGitRepoWithOrigin(t *testing.T) (repoDir, bareOriginDir, originMainSHA string) {
	t.Helper()

	bareOriginDir = t.TempDir()
	mustGit(t, bareOriginDir, "init", "--bare", "--initial-branch=main")

	repoDir = t.TempDir()
	mustGit(t, repoDir, "init", "--initial-branch=main")
	mustGit(t, repoDir, "config", "user.name", "Test")
	mustGit(t, repoDir, "config", "user.email", "test@test.local")
	mustGit(t, repoDir, "commit", "--allow-empty", "-m", "initial commit")
	mustGit(t, repoDir, "remote", "add", "origin", bareOriginDir)
	mustGit(t, repoDir, "push", "-u", "origin", "main")

	// Advance origin/main from a second clone so local main is stale while origin/main is ahead.
	pusher := t.TempDir()
	mustGit(t, pusher, "clone", bareOriginDir, ".")
	mustGit(t, pusher, "config", "user.name", "Test")
	mustGit(t, pusher, "config", "user.email", "test@test.local")
	mustGit(t, pusher, "commit", "--allow-empty", "-m", "upstream advance on origin/main")
	mustGit(t, pusher, "push", "origin", "main")
	originMainSHA = strings.TrimSpace(mustGit(t, pusher, "rev-parse", "HEAD"))

	return repoDir, bareOriginDir, originMainSHA
}

func mustGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := execwrap.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "git %v in %s failed: %s", args, dir, string(out))
	return string(out)
}

func TestProvisionPlanBranch_DryRunDoesNotMutateRepo(t *testing.T) {
	t.Parallel()
	repoDir, _, _ := setupTempGitRepoWithOrigin(t)

	res, err := ProvisionPlanBranch(context.Background(), PlanBranchOptions{
		PlanID:  "PRI-DRY-001",
		BaseRef: "origin/main",
		RepoDir: repoDir,
		DryRun:  true,
	})
	require.NoError(t, err)
	assert.Equal(t, "PRI-DRY-001", res.PlanID)
	assert.Equal(t, "integration/PRI-DRY-001", res.Branch)
	assert.Equal(t, "origin/main", res.BaseRef)
	assert.Equal(t, "dry_run_create", res.Action)
	assert.True(t, res.DryRun)
	assert.False(t, res.Fetched)
	assert.NotEmpty(t, res.BaseCommit)
	assert.Contains(t, res.Commands, "git fetch origin main")
	assert.Contains(t, res.Commands, "git checkout -b integration/PRI-DRY-001 origin/main")

	// Verify repo is still on main and integration/PRI-DRY-001 was NOT created.
	cur := strings.TrimSpace(mustGit(t, repoDir, "rev-parse", "--abbrev-ref", "HEAD"))
	assert.Equal(t, "main", cur)
	assert.False(t, gitLocalBranchExists(context.Background(), repoDir, "integration/PRI-DRY-001"))
}

func TestProvisionPlanBranch_FetchesOriginAndCreatesFromTip(t *testing.T) {
	t.Parallel()
	repoDir, _, originMainSHA := setupTempGitRepoWithOrigin(t)

	res, err := ProvisionPlanBranch(context.Background(), PlanBranchOptions{
		PlanID:  "PRI-REAL-001",
		BaseRef: "origin/main",
		RepoDir: repoDir,
	})
	require.NoError(t, err)
	assert.Equal(t, "integration/PRI-REAL-001", res.Branch)
	assert.Equal(t, "create", res.Action)
	assert.True(t, res.Fetched)
	assert.Equal(t, originMainSHA, res.BaseCommit)

	cur := strings.TrimSpace(mustGit(t, repoDir, "rev-parse", "--abbrev-ref", "HEAD"))
	assert.Equal(t, "integration/PRI-REAL-001", cur)
	headSHA := strings.TrimSpace(mustGit(t, repoDir, "rev-parse", "HEAD"))
	assert.Equal(t, originMainSHA, headSHA, "integration branch must point to fetched origin/main tip")

	// Switch back to main and re-run: should idempotently check out existing integration branch.
	mustGit(t, repoDir, "checkout", "main")
	res2, err := ProvisionPlanBranch(context.Background(), PlanBranchOptions{
		PlanID:  "PRI-REAL-001",
		BaseRef: "origin/main",
		RepoDir: repoDir,
	})
	require.NoError(t, err)
	assert.Equal(t, "checkout_existing", res2.Action)
	cur2 := strings.TrimSpace(mustGit(t, repoDir, "rev-parse", "--abbrev-ref", "HEAD"))
	assert.Equal(t, "integration/PRI-REAL-001", cur2)
}

func TestProvisionPlanBranch_FailsClosedOnInvalidInputOrMissingBase(t *testing.T) {
	t.Parallel()
	repoDir, _, _ := setupTempGitRepoWithOrigin(t)

	_, err := ProvisionPlanBranch(context.Background(), PlanBranchOptions{
		PlanID:  "../evil",
		RepoDir: repoDir,
	})
	require.Error(t, err)

	_, err = ProvisionPlanBranch(context.Background(), PlanBranchOptions{
		PlanID:  "PRI-MISSING-BASE",
		BaseRef: "nonexistent/branch",
		RepoDir: repoDir,
		NoFetch: true,
	})
	require.Error(t, err)
}

func TestPlanCmd_CLISurfaceAndJSONDryRun(t *testing.T) {
	repoDir, _, _ := setupTempGitRepoWithOrigin(t)
	t.Chdir(repoDir)

	root := NewPlanCmd()
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&out)
	root.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &out))
	root.SetArgs([]string{"branch", "PRI-CLI-001", "--dry-run", "--format", "json"})

	require.NoError(t, root.Execute())

	var res PlanBranchResult
	require.NoError(t, json.Unmarshal(out.Bytes(), &res), "output: %s", out.String())
	assert.Equal(t, "integration/PRI-CLI-001", res.Branch)
	assert.Equal(t, "dry_run_create", res.Action)
	assert.True(t, res.DryRun)
}
