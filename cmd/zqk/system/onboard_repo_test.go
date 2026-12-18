package system

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func seedOnboardRepoCredentials(t *testing.T, root string) string {
	t.Helper()
	credPath := paths.CredentialsPath(root)
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(credPath), paths.DirPerm755))
	require.NoError(t, fileutil.WriteSecureFile(credPath, []byte("ACC-USER-EXISTING\n")))
	return credPath
}

func TestOnboardRepoGuards_RefuseCredentialClobber(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	credPath := seedOnboardRepoCredentials(t, root)

	err := validateOnboardRepoWriteTargets(root, []string{credPath, filepath.Join(root, "README.md")})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "credentials")
}

func TestOnboardRepoGuards_RefuseSymlinkedREADMETarget(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	realREADME := filepath.Join(root, "REAL_README.md")
	require.NoError(t, fileutil.WriteFile(realREADME, []byte("# real\n"), paths.FilePerm644))
	linkPath := filepath.Join(root, "README.md")
	require.NoError(t, fileutil.Symlink(realREADME, linkPath))

	err := validateOnboardRepoWriteTargets(root, []string{linkPath})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "symlink")
}

func TestOnboardRepoGuards_AllowSafeWriteTargets(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	cachePath := filepath.Join(root, paths.ProjectDataDir, "cache", "ast_symbols.json")
	err := validateOnboardRepoWriteTargets(root, []string{cachePath})
	require.NoError(t, err)
}

func TestOnboardRepo_CommandRegistered(t *testing.T) {
	cmd := NewOnboardRepoCmd()
	require.NotNil(t, cmd)
	assert.Equal(t, "onboard-repo", cmd.Name())
	assert.NotNil(t, cmd.Flags().Lookup("dry-run"))
	assert.NotNil(t, cmd.Flags().Lookup("skip-ast-prime"))
	assert.NotNil(t, cmd.Flags().Lookup("skip-seat"))
	assert.NotNil(t, cmd.Flags().Lookup("skip-tracker-sync"))
	assert.NotNil(t, cmd.Flags().Lookup("seats"))
	assert.NotNil(t, cmd.Flags().Lookup("github-repo"))
	assert.NotNil(t, cmd.Flags().Lookup("linear-team"))
}

func TestOnboardRepo_DryRunNeverMutatesTrackedFiles(t *testing.T) {
	isolateSystemTestHostEnv(t)
	root := setupOnboardRepoTestRepo(t)

	tracked := filepath.Join(root, "main.go")
	before, err := fileutil.ReadFile(tracked)
	require.NoError(t, err)

	credPath := seedOnboardRepoCredentials(t, root)
	credBefore, err := fileutil.ReadFile(credPath)
	require.NoError(t, err)

	cmd := NewOnboardRepoCmd()
	out, err := executeCycle12Command(t, cmd, "--dry-run", "--skip-seat", "--format", "json")
	require.NoError(t, err, "dry-run output: %s", out)

	after, err := fileutil.ReadFile(tracked)
	require.NoError(t, err)
	assert.Equal(t, string(before), string(after), "tracked file must be unchanged after --dry-run")

	credAfter, err := fileutil.ReadFile(credPath)
	require.NoError(t, err)
	assert.Equal(t, string(credBefore), string(credAfter), "credentials must never be clobbered")

	// Dry-run must not leave AST cache artifacts either when skip is false —
	// but with skip-seat we still exercise AST prime dry-run (no writes).
	astCache := filepath.Join(root, paths.ProjectDataDir, "cache", "ast_symbols.json")
	assert.False(t, fileutil.Exists(astCache), "dry-run must not write AST cache")
}

func TestOnboardRepo_IdempotentASTPrimeAndNoStarterSpine(t *testing.T) {
	isolateSystemTestHostEnv(t)
	root := setupOnboardRepoTestRepo(t)

	cmd := NewOnboardRepoCmd()
	out1, err := executeCycle12Command(t, cmd, "--skip-seat", "--skip-tracker-sync", "--format", "json")
	require.NoError(t, err, "first run: %s", out1)

	astCache := filepath.Join(root, paths.ProjectDataDir, "cache", "ast_symbols.json")
	require.True(t, fileutil.Exists(astCache), "AST cache must exist after onboard-repo")

	out2, err := executeCycle12Command(t, cmd, "--skip-seat", "--skip-tracker-sync", "--format", "json")
	require.NoError(t, err, "second run (idempotent): %s", out2)

	// No starter-spine objects should appear under process drafts/CAS from this command.
	starterGlob := filepath.Join(root, paths.ProjectDataDir, "process", "**", "*STARTER*")
	matches, err := filepath.Glob(starterGlob)
	require.NoError(t, err)
	assert.Empty(t, matches, "onboard-repo must not seed starter spine objects")
}

func setupOnboardRepoTestRepo(t *testing.T) string {
	t.Helper()
	root := setupCycle12ProjectEnv(t)

	// Register RemoveAll(.zqk) first so LIFO runs it AFTER WaitWAL/CAS teardown.
	// git init below makes ScrubProjectRootForTempCleanup treat this root as a worktree
	// and skip whole-tree scrub; leftover .zqk/wal then fails t.TempDir RemoveAll.
	t.Cleanup(func() {
		_ = fileutil.RemoveAll(filepath.Join(root, paths.ProjectDataDir))
	})
	testkit.RegisterTempProjectTeardown(t, root, nil)

	tracked := filepath.Join(root, "main.go")
	require.NoError(t, fileutil.WriteFile(tracked, []byte("package main\n\nfunc main() {}\n"), paths.FilePerm644))

	cmd := testkit.ManagedCommand(t, t.Context(), "git", "init")
	cmd.Dir = root
	require.NoError(t, cmd.Run())
	cmd = testkit.ManagedCommand(t, t.Context(), "git", "config", "user.name", "ZQK Agent")
	cmd.Dir = root
	require.NoError(t, cmd.Run())
	cmd = testkit.ManagedCommand(t, t.Context(), "git", "config", "user.email", "agent@zqk.dev")
	cmd.Dir = root
	require.NoError(t, cmd.Run())
	cmd = testkit.ManagedCommand(t, t.Context(), "git", "add", "main.go")
	cmd.Dir = root
	require.NoError(t, cmd.Run())
	cmd = testkit.ManagedCommand(t, t.Context(), "git", "commit", "-m", "initial")
	cmd.Dir = root
	require.NoError(t, cmd.Run())

	originalDir, err := fileutil.Getwd()
	require.NoError(t, err)
	t.Cleanup(func() {
		if chdirErr := fileutil.Chdir(originalDir); chdirErr != nil {
			t.Errorf("restore cwd: %v", chdirErr)
		}
	})
	require.NoError(t, fileutil.Chdir(root))
	return root
}
