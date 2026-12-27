package plan

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/strutil"
	"github.com/zqk-os/zqk/pkg/testkit"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func initTempPlanGitRepo(t *testing.T) string {
	t.Helper()
	repo := t.TempDir()
	for _, args := range [][]string{
		{"git", "init", "-b", "main"},
		{"git", "config", "user.email", "test@zqk.dev"},
		{"git", "config", "user.name", "ZQK Test"},
	} {
		cmd := testkit.ManagedCommand(t, t.Context(), args[0], args[1:]...)
		cmd.Dir = repo
		require.NoError(t, cmd.Run(), "git setup %v failed", args)
	}
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(repo, "README.md"), []byte("hello\n")))
	for _, args := range [][]string{
		{"git", "add", "README.md"},
		{"git", "commit", "-m", "initial commit"},
	} {
		cmd := testkit.ManagedCommand(t, t.Context(), args[0], args[1:]...)
		cmd.Dir = repo
		require.NoError(t, cmd.Run(), "git commit %v failed", args)
	}
	return repo
}

func TestPlanBranch_ValidationAndFormattingHelpers(t *testing.T) {
	require.Error(t, validatePlanIDForBranch(""))
	require.Error(t, validatePlanIDForBranch("PRI..BAD"))
	require.Error(t, validatePlanIDForBranch("PRI BAD"))
	require.Error(t, validatePlanIDForBranch("PRI~1"))
	require.NoError(t, validatePlanIDForBranch("PRI-123456-abcd"))

	r, b, ok := splitRemoteRef("main")
	assert.False(t, ok)
	assert.Empty(t, r)
	assert.Empty(t, b)

	_, _, ok = splitRemoteRef("/main")
	assert.False(t, ok)
	_, _, ok = splitRemoteRef("origin/")
	assert.False(t, ok)
	r, b, ok = splitRemoteRef("origin/main")
	assert.True(t, ok)
	assert.Equal(t, "origin", r)
	assert.Equal(t, "main", b)

	assert.Equal(t, "abc123", strutil.ShortHash("abc123", planShortSHALen))
	assert.Equal(t, "0123456789", strutil.ShortHash("0123456789abcdef", planShortSHALen))

	text := formatPlanBranchText(&PlanBranchResult{
		PlanID:       "PRI-EDGE-1",
		Branch:       "integration/PRI-EDGE-1",
		BaseRef:      "origin/main",
		BaseCommit:   "0123456789abcdef",
		WorktreePath: "/tmp/wt-edge",
		Action:       "dry_run_worktree_create",
		DryRun:       true,
		Fetched:      true,
		Commands:     []string{"git fetch origin main", "git worktree add -b integration/PRI-EDGE-1 /tmp/wt-edge origin/main"},
	})
	assert.Contains(t, text, "[dry-run] Plan branch: integration/PRI-EDGE-1")
	assert.Contains(t, text, "Worktree    : /tmp/wt-edge")
	assert.Contains(t, text, "Fetched     : yes")
	assert.Contains(t, text, "$ git fetch origin main")
}

func TestProvisionPlanBranch_EdgeCasesAndDryRunModes(t *testing.T) {
	repo := initTempPlanGitRepo(t)

	// Checkout + worktree mutual exclusion.
	_, err := ProvisionPlanBranch(context.Background(), PlanBranchOptions{
		PlanID:       "PRI-MUTEX-1",
		RepoDir:      repo,
		Checkout:     true,
		WorktreePath: filepath.Join(t.TempDir(), "wt"),
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--checkout and --worktree cannot be used together")

	// Unresolvable base ref.
	_, err = ProvisionPlanBranch(context.Background(), PlanBranchOptions{
		PlanID:  "PRI-BADBASE-1",
		RepoDir: repo,
		BaseRef: "refs/heads/does-not-exist",
		NoFetch: true,
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "could not be resolved")

	// Empty non-git directory fails detectTrunkBaseRef.
	_, err = ProvisionPlanBranch(context.Background(), PlanBranchOptions{
		PlanID:  "PRI-NOGIT-1",
		RepoDir: t.TempDir(),
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "could not auto-detect trunk base ref")

	// Dry-run checkout create (on clean repo without daemons).
	resCheckoutCreate, err := ProvisionPlanBranch(context.Background(), PlanBranchOptions{
		PlanID:   "PRI-EDGE-2",
		RepoDir:  repo,
		BaseRef:  "main",
		NoFetch:  true,
		Checkout: true,
		DryRun:   true,
	})
	require.NoError(t, err)
	assert.Equal(t, "dry_run_checkout_create", resCheckoutCreate.Action)

	// Create branch ref-only first, then exercise dry_run_exists, dry_run_worktree_existing, and dry_run_checkout_existing.
	resCreate, err := ProvisionPlanBranch(context.Background(), PlanBranchOptions{
		PlanID:  "PRI-EDGE-3",
		RepoDir: repo,
		BaseRef: "main",
		NoFetch: true,
	})
	require.NoError(t, err)
	assert.Equal(t, "create", resCreate.Action)

	resDryExists, err := ProvisionPlanBranch(context.Background(), PlanBranchOptions{
		PlanID:  "PRI-EDGE-3",
		RepoDir: repo,
		BaseRef: "main",
		NoFetch: true,
		DryRun:  true,
	})
	require.NoError(t, err)
	assert.Equal(t, "dry_run_exists", resDryExists.Action)

	resDryWtExisting, err := ProvisionPlanBranch(context.Background(), PlanBranchOptions{
		PlanID:       "PRI-EDGE-3",
		RepoDir:      repo,
		BaseRef:      "main",
		NoFetch:      true,
		DryRun:       true,
		WorktreePath: filepath.Join(t.TempDir(), "wt-existing"),
	})
	require.NoError(t, err)
	assert.Equal(t, "dry_run_worktree_existing", resDryWtExisting.Action)

	resDryCoExisting, err := ProvisionPlanBranch(context.Background(), PlanBranchOptions{
		PlanID:   "PRI-EDGE-3",
		RepoDir:  repo,
		BaseRef:  "main",
		NoFetch:  true,
		DryRun:   true,
		Checkout: true,
	})
	require.NoError(t, err)
	assert.Equal(t, "dry_run_checkout_existing", resDryCoExisting.Action)
}

func TestReadLiveProjectPIDFile_AndDetectMCPDaemons(t *testing.T) {
	projectRoot := t.TempDir()
	mcpDir := paths.MCPDirPath(projectRoot)
	require.NoError(t, fileutil.EnsureDir(filepath.Join(mcpDir, "subdir")))

	// Missing file returns false.
	pid, alive := readLiveProjectPIDFile(filepath.Join(mcpDir, "missing.pid"), projectRoot)
	assert.Equal(t, 0, pid)
	assert.False(t, alive)

	// Key-value lock metadata with foreign project root is ignored.
	foreignPath := filepath.Join(mcpDir, "daemon-foreign.pid")
	foreignContent := fmt.Sprintf("pid: %d\nproject_root: /tmp/some-other-project-root\n", os.Getpid())
	require.NoError(t, fileutil.WriteStandardFile(foreignPath, []byte(foreignContent)))
	pid, alive = readLiveProjectPIDFile(foreignPath, projectRoot)
	assert.Equal(t, 0, pid)
	assert.False(t, alive)

	// Key-value lock metadata with matching project root & live PID is detected.
	localPath := filepath.Join(mcpDir, "daemon-local.pid")
	localContent := fmt.Sprintf("pid: %d\nproject_root: %s\n", os.Getpid(), projectRoot)
	require.NoError(t, fileutil.WriteStandardFile(localPath, []byte(localContent)))

	detected := detectRunningProjectDaemons(projectRoot)
	require.NotEmpty(t, detected)
	assert.Contains(t, detected[0], "mcp:daemon-local")
}

func TestPlanBranch_GitDiffZQKAndCheckoutSafetyRefusal(t *testing.T) {
	repo := initTempPlanGitRepo(t)

	// Create a branch with a .zqk/ change so gitDiffDetectsZQKChanges returns true.
	for _, args := range [][]string{
		{"git", "checkout", "-b", "other-zqk-branch"},
	} {
		cmd := testkit.ManagedCommand(t, t.Context(), args[0], args[1:]...)
		cmd.Dir = repo
		require.NoError(t, cmd.Run())
	}
	zqkFile := filepath.Join(repo, paths.ProjectDataDir, "marker.txt")
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(zqkFile)))
	require.NoError(t, fileutil.WriteStandardFile(zqkFile, []byte("v1\n")))
	for _, args := range [][]string{
		{"git", "add", ".zqk/marker.txt"},
		{"git", "commit", "-m", "add zqk marker"},
		{"git", "checkout", "main"},
	} {
		cmd := testkit.ManagedCommand(t, t.Context(), args[0], args[1:]...)
		cmd.Dir = repo
		require.NoError(t, cmd.Run())
	}

	assert.False(t, gitDiffDetectsZQKChanges(context.Background(), repo, "HEAD"))
	assert.True(t, gitDiffDetectsZQKChanges(context.Background(), repo, "other-zqk-branch"))
	assert.False(t, gitRemoteExists(context.Background(), repo, "origin"))
}
