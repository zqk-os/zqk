package app

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/execwrap"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func TestBrownfieldCommands_RequirementsMetadata(t *testing.T) {
	root := NewRootCommand()
	pathsToCheck := [][]string{
		{"prime"},
		{"grep"},
		{"impact"},
		{"refactor"},
		{"refactor", "rename"},
		{"refactor", "move"},
		{"refactor", "edit"},
	}
	for _, cmdArgs := range pathsToCheck {
		cmd, _, err := root.Find(cmdArgs)
		require.NoError(t, err, "find %v", cmdArgs)
		require.NotNil(t, cmd, "cmd %v", cmdArgs)

		assert.True(t, cli.SessionOptional(cmd), "%v must be session-optional", cmdArgs)
		assert.Equal(t, "false", cmd.Annotations[cli.AnnRequiresStorage], "%v AnnRequiresStorage", cmdArgs)
		assert.Equal(t, "false", cmd.Annotations[cli.AnnRequiresSession], "%v AnnRequiresSession", cmdArgs)
		assert.Equal(t, "false", cmd.Annotations[cli.AnnRequiresSchedulerCheck], "%v AnnRequiresSchedulerCheck", cmdArgs)

		req := cli.GetCommandRequirements(root, cmdArgs)
		assert.False(t, req.RequiresStorage, "%v GetCommandRequirements.RequiresStorage", cmdArgs)
		assert.False(t, req.RequiresSession, "%v GetCommandRequirements.RequiresSession", cmdArgs)
		assert.False(t, req.RequiresSchedulerCheck, "%v GetCommandRequirements.RequiresSchedulerCheck", cmdArgs)
	}
}

func TestBrownfieldCommands_UninitializedRepo_NoAuthBypass(t *testing.T) {
	home := t.TempDir()
	repo := t.TempDir()

	t.Setenv(zqkenv.OSHome().Name(), home)
	t.Setenv(zqkenv.TestBypassAuth().Name(), "0")
	t.Setenv(zqkenv.ProjectRoot().Name(), "")
	t.Setenv(zqkenv.TestRoot().Name(), "")
	t.Setenv("ZQK_TEST_DATA_DIR", "")
	t.Setenv(zqkenv.APIKey().Name(), "")
	t.Setenv(zqkenv.AccountID().Name(), "")
	t.Setenv(zqkenv.SessionID().Name(), "")
	t.Setenv("XDG_CACHE_HOME", t.TempDir())

	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(repo, "go.mod"), []byte("module example.com/brownfield\n\ngo 1.24\n")))
	calcDir := filepath.Join(repo, "calc")
	require.NoError(t, fileutil.EnsureDir(calcDir))
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(calcDir, "calc.go"), []byte("package calc\n\nfunc ComputeValue(n int) int { return n * 2 }\n\nfunc Helper() int { return ComputeValue(3) }\n")))
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(calcDir, "extra.go"), []byte("package calc\n\nfunc Extra() int { return 1 }\n")))

	runGit := func(args ...string) string {
		cmd := execwrap.Command("git", args...)
		cmd.Dir = repo
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "git %v failed: %s", args, string(out))
		return string(out)
	}
	runGit("init", "-q")
	runGit("config", "user.email", "test@example.com")
	runGit("config", "user.name", "Test")
	runGit("add", ".")
	runGit("commit", "-q", "-m", "init")

	origDir, err := fileutil.Getwd()
	require.NoError(t, err)
	t.Cleanup(func() { _ = fileutil.Chdir(origDir) })
	require.NoError(t, fileutil.Chdir(repo))

	origArgs := os.Args
	t.Cleanup(func() { os.Args = origArgs })

	root := NewRootCommand()
	execBrownfield := func(args ...string) (string, error) {
		var outBuf, errBuf bytes.Buffer
		os.Args = append([]string{"zqk"}, args...)
		root.SetOut(&outBuf)
		root.SetErr(&errBuf)
		root.SetArgs(args)
		execErr := root.Execute()
		return outBuf.String() + errBuf.String(), execErr
	}

	out, err := execBrownfield("prime", "-f", "json")
	require.NoError(t, err, "prime failed: %s", out)
	assert.Contains(t, out, `"success": true`)
	assert.FileExists(t, filepath.Join(repo, paths.ProjectDataDir, paths.CacheDir, "trigram.idx"))
	assert.FileExists(t, filepath.Join(repo, paths.ProjectDataDir, paths.CacheDir, "ast_symbols.json"))
	assert.FileExists(t, filepath.Join(repo, paths.ProjectDataDir, paths.CacheDir, "prime_manifest.json"))

	out, err = execBrownfield("grep", "--ast", "--kind", "func", "-f", "compact")
	require.NoError(t, err, "grep failed: %s", out)
	assert.Contains(t, out, "ComputeValue")

	out, err = execBrownfield("impact", "ComputeValue", "-f", "json")
	require.NoError(t, err, "impact failed: %s", out)
	assert.Contains(t, out, `"ComputeValue"`)

	out, err = execBrownfield("refactor", "rename", "ComputeValue", "Doubled", "-f", "json")
	require.NoError(t, err, "refactor rename failed: %s", out)
	assert.Contains(t, out, `"dry_run": true`)

	out, err = execBrownfield("refactor", "move", "Helper", "calc/calc.go", "calc/extra.go", "-f", "json")
	require.NoError(t, err, "refactor move failed: %s", out)
	assert.Contains(t, out, `"dry_run": true`)

	out, err = execBrownfield("refactor", "edit", "calc/extra.go", "--action", "append", "--template", "func Added() int { return 2 }", "-f", "json")
	require.NoError(t, err, "refactor edit failed: %s", out)
	assert.Contains(t, out, `"dry_run": true`)

	// Second prime run (now .zqk/cache/ exists) must still not create .zqk/process/
	out, err = execBrownfield("prime", "-f", "json")
	require.NoError(t, err, "second prime failed: %s", out)

	// Session-requiring command must still fail closed with kernel-not-initialized hint
	out, err = execBrownfield("object", "list", "backlog_item")
	require.Error(t, err)
	assert.True(t, strings.Contains(err.Error(), "kernel not initialized"), "unexpected object list error: %v (%s)", err, out)

	assert.NoDirExists(t, filepath.Join(repo, paths.ProcessDir))
	assert.Empty(t, strings.TrimSpace(runGit("status", "--porcelain", "--untracked-files=no")))
}
