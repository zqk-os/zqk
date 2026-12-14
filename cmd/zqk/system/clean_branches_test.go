package system

import (
	"bytes"
	"context"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/execwrap"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestCleanBranchesCmd_DryRunFlagAndOutput(t *testing.T) {
	repoDir := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := execwrap.Command("git", args...)
		cmd.Dir = repoDir
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "git %v failed: %s", args, string(out))
	}
	run("init", "-b", "main")
	run("config", "user.name", "ZQK Test")
	run("config", "user.email", "test@zqk.dev")
	require.NoError(t, fileutil.WriteFile(filepath.Join(repoDir, "README.md"), []byte("hi\n"), paths.FilePerm644))
	run("add", "README.md")
	run("commit", "-m", "initial")
	run("branch", "feat/merged-local")

	origDir, err := fileutil.Getwd()
	require.NoError(t, err)
	require.NoError(t, fileutil.Chdir(repoDir))
	t.Cleanup(func() { _ = fileutil.Chdir(origDir) })

	cmd := NewCleanBranchesCmd()
	var stdout, stderr bytes.Buffer
	cmd.SetOut(&stdout)
	cmd.SetErr(&stderr)
	cmd.SetContext(context.Background())
	cmd.SetArgs([]string{"--dry-run", "--inactive-hours", "0", "--targets", "main"})

	err = cmd.Execute()
	require.NoError(t, err, "stderr: %s", stderr.String())
	assert.Contains(t, stdout.String(), "[dry-run] Would prune branch feat/merged-local")
	assert.Contains(t, stdout.String(), "[dry-run] 1 stale branches would be pruned.")

	// Verify local branch was NOT deleted in dry-run mode.
	checkCmd := execwrap.Command("git", "show-ref", "--verify", "--quiet", "refs/heads/feat/merged-local")
	checkCmd.Dir = repoDir
	assert.NoError(t, checkCmd.Run(), "dry-run must preserve local branch")
}
