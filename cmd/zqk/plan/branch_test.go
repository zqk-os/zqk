package plan

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/diskmaint"
	"github.com/zqk-os/zqk/pkg/execwrap"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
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

func setupLocalOnlyRepo(t *testing.T, initialBranch string) (repoDir, headSHA string) {
	t.Helper()

	repoDir = t.TempDir()
	mustGit(t, repoDir, "init", "--initial-branch="+initialBranch)
	mustGit(t, repoDir, "config", "user.name", "Test")
	mustGit(t, repoDir, "config", "user.email", "test@test.local")
	mustGit(t, repoDir, "commit", "--allow-empty", "-m", "initial commit on "+initialBranch)
	headSHA = strings.TrimSpace(mustGit(t, repoDir, "rev-parse", "HEAD"))
	return repoDir, headSHA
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
	assert.Contains(t, res.Commands, "git branch integration/PRI-DRY-001 origin/main")

	// Verify repo is still on main and integration/PRI-DRY-001 was NOT created.
	cur := strings.TrimSpace(mustGit(t, repoDir, "rev-parse", "--abbrev-ref", "HEAD"))
	assert.Equal(t, "main", cur)
	assert.False(t, gitLocalBranchExists(context.Background(), repoDir, "integration/PRI-DRY-001"))
}

func TestProvisionPlanBranch_RefOnlyDefaultDoesNotCheckoutPrimaryTree(t *testing.T) {
	t.Parallel()
	repoDir, _, originMainSHA := setupTempGitRepoWithOrigin(t)

	res, err := ProvisionPlanBranch(context.Background(), PlanBranchOptions{
		PlanID:  "PRI-REF-001",
		BaseRef: "origin/main",
		RepoDir: repoDir,
	})
	require.NoError(t, err)
	assert.Equal(t, "integration/PRI-REF-001", res.Branch)
	assert.Equal(t, "create", res.Action)
	assert.True(t, res.Fetched)
	assert.Equal(t, originMainSHA, res.BaseCommit)
	assert.Contains(t, res.Commands, "git branch integration/PRI-REF-001 origin/main")

	// Primary working tree MUST remain on main (no checkout!).
	cur := strings.TrimSpace(mustGit(t, repoDir, "rev-parse", "--abbrev-ref", "HEAD"))
	assert.Equal(t, "main", cur, "default plan branch must not switch the primary working tree")

	// The branch ref itself must exist and point to the fetched origin/main tip.
	branchSHA := strings.TrimSpace(mustGit(t, repoDir, "rev-parse", "refs/heads/integration/PRI-REF-001"))
	assert.Equal(t, originMainSHA, branchSHA)

	// Re-running when branch already exists is an idempotent no-op ("exists").
	res2, err := ProvisionPlanBranch(context.Background(), PlanBranchOptions{
		PlanID:  "PRI-REF-001",
		BaseRef: "origin/main",
		RepoDir: repoDir,
		NoFetch: true,
	})
	require.NoError(t, err)
	assert.Equal(t, "exists", res2.Action)
	assert.Empty(t, res2.Commands)

	// Dry-run when branch already exists reports "dry_run_exists".
	res3, err := ProvisionPlanBranch(context.Background(), PlanBranchOptions{
		PlanID:  "PRI-REF-001",
		BaseRef: "origin/main",
		RepoDir: repoDir,
		NoFetch: true,
		DryRun:  true,
	})
	require.NoError(t, err)
	assert.Equal(t, "dry_run_exists", res3.Action)
}

func TestProvisionPlanBranch_WorktreeCreateAndExisting(t *testing.T) {
	t.Parallel()
	repoDir, _, originMainSHA := setupTempGitRepoWithOrigin(t)

	wtPath := filepath.Join(t.TempDir(), "wt-pri-001")

	// Dry-run worktree creation does not create directory or branch.
	dryRes, err := ProvisionPlanBranch(context.Background(), PlanBranchOptions{
		PlanID:       "PRI-WT-001",
		BaseRef:      "origin/main",
		RepoDir:      repoDir,
		WorktreePath: wtPath,
		DryRun:       true,
	})
	require.NoError(t, err)
	assert.Equal(t, "dry_run_worktree_create", dryRes.Action)
	assert.Equal(t, wtPath, dryRes.WorktreePath)
	assert.Contains(t, dryRes.Commands, fmt.Sprintf("git worktree add -b integration/PRI-WT-001 %s origin/main", wtPath))
	_, statErr := os.Stat(wtPath)
	assert.True(t, os.IsNotExist(statErr))

	// Real worktree creation provisions branch and worktree while leaving primary tree on main.
	res, err := ProvisionPlanBranch(context.Background(), PlanBranchOptions{
		PlanID:       "PRI-WT-001",
		BaseRef:      "origin/main",
		RepoDir:      repoDir,
		WorktreePath: wtPath,
	})
	require.NoError(t, err)
	assert.Equal(t, "worktree_create", res.Action)
	assert.Equal(t, wtPath, res.WorktreePath)
	assert.True(t, res.Fetched)

	primaryCur := strings.TrimSpace(mustGit(t, repoDir, "rev-parse", "--abbrev-ref", "HEAD"))
	assert.Equal(t, "main", primaryCur)
	wtCur := strings.TrimSpace(mustGit(t, wtPath, "rev-parse", "--abbrev-ref", "HEAD"))
	assert.Equal(t, "integration/PRI-WT-001", wtCur)
	wtSHA := strings.TrimSpace(mustGit(t, wtPath, "rev-parse", "HEAD"))
	assert.Equal(t, originMainSHA, wtSHA)
	link, linked, linkErr := diskmaint.ReadWorktreeTaskLink(context.Background(), wtPath)
	require.NoError(t, linkErr)
	assert.True(t, linked, "plan worktree must be linked to its plan for disk maintenance")
	assert.Equal(t, "PRI-WT-001", link.TaskID)
	assert.Equal(t, "integration/PRI-WT-001", link.Branch)

	// Existing branch ref -> --worktree adds a worktree without -b.
	_, err = ProvisionPlanBranch(context.Background(), PlanBranchOptions{
		PlanID:  "PRI-WT-002",
		BaseRef: "origin/main",
		RepoDir: repoDir,
		NoFetch: true,
	})
	require.NoError(t, err)

	wtPath2 := filepath.Join(t.TempDir(), "wt-pri-002")
	res2, err := ProvisionPlanBranch(context.Background(), PlanBranchOptions{
		PlanID:       "PRI-WT-002",
		BaseRef:      "origin/main",
		RepoDir:      repoDir,
		WorktreePath: wtPath2,
		NoFetch:      true,
	})
	require.NoError(t, err)
	assert.Equal(t, "worktree_existing", res2.Action)
	assert.Contains(t, res2.Commands, fmt.Sprintf("git worktree add %s integration/PRI-WT-002", wtPath2))
	wt2Cur := strings.TrimSpace(mustGit(t, wtPath2, "rev-parse", "--abbrev-ref", "HEAD"))
	assert.Equal(t, "integration/PRI-WT-002", wt2Cur)
}

func TestProvisionPlanBranch_CheckoutOptInAndGuards(t *testing.T) {
	t.Parallel()

	t.Run("explicit checkout succeeds on clean repo without daemons or .zqk diff", func(t *testing.T) {
		t.Parallel()
		repoDir, _, originMainSHA := setupTempGitRepoWithOrigin(t)

		res, err := ProvisionPlanBranch(context.Background(), PlanBranchOptions{
			PlanID:   "PRI-CO-001",
			BaseRef:  "origin/main",
			RepoDir:  repoDir,
			Checkout: true,
		})
		require.NoError(t, err)
		assert.Equal(t, "checkout_create", res.Action)
		assert.Equal(t, originMainSHA, res.BaseCommit)
		cur := strings.TrimSpace(mustGit(t, repoDir, "rev-parse", "--abbrev-ref", "HEAD"))
		assert.Equal(t, "integration/PRI-CO-001", cur)

		// Switch back to main and re-run with --checkout -> checkout_existing.
		mustGit(t, repoDir, "checkout", "main")
		res2, err := ProvisionPlanBranch(context.Background(), PlanBranchOptions{
			PlanID:   "PRI-CO-001",
			BaseRef:  "origin/main",
			RepoDir:  repoDir,
			Checkout: true,
			NoFetch:  true,
		})
		require.NoError(t, err)
		assert.Equal(t, "checkout_existing", res2.Action)
		cur2 := strings.TrimSpace(mustGit(t, repoDir, "rev-parse", "--abbrev-ref", "HEAD"))
		assert.Equal(t, "integration/PRI-CO-001", cur2)
	})

	t.Run("checkout refuses when a project daemon is running unless --force", func(t *testing.T) {
		t.Parallel()
		repoDir, _, _ := setupTempGitRepoWithOrigin(t)

		// Simulate an active scheduler daemon using the current test process PID.
		schedPIDPath := paths.SchedulerPIDFilePath(repoDir)
		require.NoError(t, fileutil.EnsureDir(filepath.Dir(schedPIDPath)))
		require.NoError(t, fileutil.WriteFile(schedPIDPath, []byte(fmt.Sprintf("%d\n", os.Getpid())), paths.FilePerm644))

		_, err := ProvisionPlanBranch(context.Background(), PlanBranchOptions{
			PlanID:   "PRI-DAEMON-001",
			BaseRef:  "origin/main",
			RepoDir:  repoDir,
			Checkout: true,
			NoFetch:  true,
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "project daemons are running")
		assert.Contains(t, err.Error(), "scheduler")
		assert.Contains(t, err.Error(), "--force")

		// Primary working tree must remain on main.
		cur := strings.TrimSpace(mustGit(t, repoDir, "rev-parse", "--abbrev-ref", "HEAD"))
		assert.Equal(t, "main", cur)

		// --force overrides the guard.
		res, err := ProvisionPlanBranch(context.Background(), PlanBranchOptions{
			PlanID:   "PRI-DAEMON-001",
			BaseRef:  "origin/main",
			RepoDir:  repoDir,
			Checkout: true,
			Force:    true,
			NoFetch:  true,
		})
		require.NoError(t, err)
		assert.Equal(t, "checkout_create", res.Action)
		curAfter := strings.TrimSpace(mustGit(t, repoDir, "rev-parse", "--abbrev-ref", "HEAD"))
		assert.Equal(t, "integration/PRI-DAEMON-001", curAfter)
	})

	t.Run("checkout refuses when tracked .zqk differs between HEAD and base unless --force", func(t *testing.T) {
		t.Parallel()
		repoDir, _, _ := setupTempGitRepoWithOrigin(t)

		// Commit a tracked .zqk/ file on local main that does not exist on origin/main.
		zqkFile := filepath.Join(repoDir, paths.ProjectDataDir, "process", "sample.yaml")
		require.NoError(t, fileutil.EnsureDir(filepath.Dir(zqkFile)))
		require.NoError(t, fileutil.WriteFile(zqkFile, []byte("id: BLI-001\n"), paths.FilePerm644))
		mustGit(t, repoDir, "add", paths.ProjectDataDir)
		mustGit(t, repoDir, "commit", "-m", "add tracked .zqk kernel state")

		_, err := ProvisionPlanBranch(context.Background(), PlanBranchOptions{
			PlanID:   "PRI-ZQKDIFF-001",
			BaseRef:  "origin/main",
			RepoDir:  repoDir,
			Checkout: true,
			NoFetch:  true,
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), ".zqk/")
		assert.Contains(t, err.Error(), "--worktree")
		assert.Contains(t, err.Error(), "--force")

		cur := strings.TrimSpace(mustGit(t, repoDir, "rev-parse", "--abbrev-ref", "HEAD"))
		assert.Equal(t, "main", cur)

		// Default ref-only mode is completely safe even when .zqk/ differs!
		refRes, err := ProvisionPlanBranch(context.Background(), PlanBranchOptions{
			PlanID:  "PRI-ZQKDIFF-001",
			BaseRef: "origin/main",
			RepoDir: repoDir,
			NoFetch: true,
		})
		require.NoError(t, err)
		assert.Equal(t, "create", refRes.Action)
		assert.Equal(t, "main", strings.TrimSpace(mustGit(t, repoDir, "rev-parse", "--abbrev-ref", "HEAD")))

		// --force overrides the .zqk/ diff guard on --checkout.
		forcedRes, err := ProvisionPlanBranch(context.Background(), PlanBranchOptions{
			PlanID:   "PRI-ZQKDIFF-001",
			BaseRef:  "origin/main",
			RepoDir:  repoDir,
			Checkout: true,
			Force:    true,
			NoFetch:  true,
		})
		require.NoError(t, err)
		assert.Equal(t, "checkout_existing", forcedRes.Action)
	})
}

func TestProvisionPlanBranch_AutoDetectTrunkBase(t *testing.T) {
	t.Parallel()

	t.Run("local-only repo with master trunk (no origin/main)", func(t *testing.T) {
		t.Parallel()
		repoDir, masterSHA := setupLocalOnlyRepo(t, "master")

		res, err := ProvisionPlanBranch(context.Background(), PlanBranchOptions{
			PlanID:  "PRI-MASTER-001",
			RepoDir: repoDir,
		})
		require.NoError(t, err)
		assert.Equal(t, "master", res.BaseRef)
		assert.Equal(t, masterSHA, res.BaseCommit)
		assert.Equal(t, "create", res.Action)
		assert.False(t, res.Fetched)
		assert.Contains(t, res.Commands, "git branch integration/PRI-MASTER-001 master")
		assert.Equal(t, "master", strings.TrimSpace(mustGit(t, repoDir, "rev-parse", "--abbrev-ref", "HEAD")))
	})

	t.Run("custom init.defaultBranch auto-detection", func(t *testing.T) {
		t.Parallel()
		repoDir, trunkSHA := setupLocalOnlyRepo(t, "trunk")
		mustGit(t, repoDir, "config", "init.defaultBranch", "trunk")

		res, err := ProvisionPlanBranch(context.Background(), PlanBranchOptions{
			PlanID:  "PRI-TRUNK-001",
			RepoDir: repoDir,
			DryRun:  true,
		})
		require.NoError(t, err)
		assert.Equal(t, "trunk", res.BaseRef)
		assert.Equal(t, trunkSHA, res.BaseCommit)
		assert.Equal(t, "dry_run_create", res.Action)
	})

	t.Run("unresolvable trunk returns clear --base hint", func(t *testing.T) {
		t.Parallel()
		repoDir, _ := setupLocalOnlyRepo(t, "custom-only-branch")
		mustGit(t, repoDir, "config", "init.defaultBranch", "nonexistent-default")

		_, err := ProvisionPlanBranch(context.Background(), PlanBranchOptions{
			PlanID:  "PRI-UNKNOWN-001",
			RepoDir: repoDir,
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "--base <ref>")
	})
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
	assert.Contains(t, err.Error(), "--base <ref>")

	_, err = ProvisionPlanBranch(context.Background(), PlanBranchOptions{
		PlanID:       "PRI-MUTEX-001",
		RepoDir:      repoDir,
		Checkout:     true,
		WorktreePath: filepath.Join(t.TempDir(), "wt"),
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "cannot be used together")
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
	assert.Equal(t, "origin/main", res.BaseRef)
	assert.Equal(t, "dry_run_create", res.Action)
	assert.True(t, res.DryRun)
	assert.Contains(t, res.Commands, "git branch integration/PRI-CLI-001 origin/main")
}
