package precommit

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/guard"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func initPreCommitTestGitRepo(t *testing.T) string {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")

	dir := t.TempDir()
	runPreCommitGit(t, dir, "init", "-b", "main")
	runPreCommitGit(t, dir, "config", "user.email", "test@example.com")
	runPreCommitGit(t, dir, "config", "user.name", "Test User")
	require.NoError(t, fileutil.WriteFile(filepath.Join(dir, "README.md"), []byte("# test\n"), paths.FilePerm644))
	runPreCommitGit(t, dir, "add", "README.md")
	runPreCommitGit(t, dir, "commit", "-m", "initial")
	return dir
}

func runPreCommitGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := testkit.ManagedCommand(t, context.Background(), "git", append([]string{"-C", dir}, args...)...)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "git %v failed: %s", args, string(out))
}

func execPreCommitStdout(ctx context.Context, cmd *cobra.Command, args ...string) (string, error) {
	var stdout, stderr bytes.Buffer
	cmd.SetContext(pkgctx.WithCommandOutputWriter(ctx, &stdout))
	cmd.SetOut(&stdout)
	cmd.SetErr(&stderr)
	cmd.SilenceErrors = true
	cmd.SilenceUsage = true
	cmd.SetArgs(args)
	err := cmd.Execute()
	return stdout.String(), err
}

func TestPreCommitAttestation_UnresolvableRootAndMissingFlags(t *testing.T) {
	setupUnresolvableRoot(t)

	_, err := execPreCommitStdout(context.Background(), NewAttestationCmd())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "project root not found")

	// Valid project root on a bare command missing attestation flags triggers FlagBag error.
	validRoot := t.TempDir()
	t.Setenv("ZQK_PROJECT_ROOT", validRoot)
	bareCmd := &cobra.Command{Use: "attestation"}
	bareCmd.SetContext(context.Background())
	err = runPreCommitAttestation(bareCmd, nil)
	require.Error(t, err)
}

func TestPreCommitAttestation_BlockedTextAndJSON(t *testing.T) {
	repo := initPreCommitTestGitRepo(t)
	require.NoError(t, fileutil.WriteFile(filepath.Join(repo, "staged.go"), []byte("package main\n"), paths.FilePerm644))
	runPreCommitGit(t, repo, "add", "staged.go")

	// Text output on blocked attestation (no attestation recorded).
	outText, err := execPreCommitStdout(context.Background(), NewAttestationCmd(), "--project-root", repo)
	require.Error(t, err)
	assert.Contains(t, outText, "Pre-commit attestation category BLOCKED:")

	// JSON output on blocked attestation.
	outJSON, err := execPreCommitStdout(context.Background(), NewAttestationCmd(), "--project-root", repo, "--json")
	require.Error(t, err)
	var parsed guard.VerifyAttestationResult
	require.NoError(t, json.Unmarshal([]byte(outJSON), &parsed))
	assert.False(t, parsed.Valid)
	assert.NotEmpty(t, parsed.Reason)
}

func TestPreCommitAttestation_PassedTextAndJSON(t *testing.T) {
	repo := initPreCommitTestGitRepo(t)
	require.NoError(t, fileutil.WriteFile(filepath.Join(repo, "attested.go"), []byte("package main\n"), paths.FilePerm644))
	runPreCommitGit(t, repo, "add", "attested.go")

	ident := guard.IdentityRecord{AccountID: "ACC-DEV", SessionID: "ZQK-PLAN274"}
	att, err := guard.RecordAttestation(context.Background(), nil, repo, guard.RecordAttestationRequest{
		Files:    []string{"attested.go"},
		Reason:   "Plan 274 attestation boundary test",
		Identity: ident,
	})
	require.NoError(t, err)

	// Text output on passing attestation.
	outText, err := execPreCommitStdout(context.Background(), NewAttestationCmd(), "--project-root", repo)
	require.NoError(t, err)
	assert.Contains(t, outText, "Pre-commit attestation category PASSED")
	assert.Contains(t, outText, att.ID)

	// JSON output on passing attestation.
	outJSON, err := execPreCommitStdout(context.Background(), NewAttestationCmd(), "--project-root", repo, "--json")
	require.NoError(t, err)
	var parsed guard.VerifyAttestationResult
	require.NoError(t, json.Unmarshal([]byte(outJSON), &parsed))
	assert.True(t, parsed.Valid)
	assert.Equal(t, att.ID, parsed.AttestationID)
}

func TestPreCommitHelpers_FlagTypeMismatchAndWriteResultFlagBagError(t *testing.T) {
	t.Parallel()

	// Wrong flag type for --project-root triggers GetString error branch.
	badRootCmd := &cobra.Command{Use: "bad-root"}
	badRootCmd.Flags().Int("project-root", 42, "wrong type")
	_, err := resolvePreCommitProjectRoot(badRootCmd)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "read --project-root flag")

	// Wrong flag type for --category triggers GetString error branch.
	dir := t.TempDir()
	badCatCmd := &cobra.Command{Use: "bad-cat"}
	badCatCmd.Flags().String("project-root", dir, "root")
	badCatCmd.Flags().Int("category", 7, "wrong type")
	_, _, err = resolvePreCommitCategory(badCatCmd, "lint")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "read --category flag")

	// Missing ok/summary/blocking/details flags triggers FlagBag error in runPreCommitWriteResult.
	partialCmd := &cobra.Command{Use: "write-result"}
	partialCmd.Flags().String("project-root", dir, "root")
	partialCmd.Flags().String("category", "lint", "category")
	err = runPreCommitWriteResult(partialCmd, nil)
	require.Error(t, err)
}
