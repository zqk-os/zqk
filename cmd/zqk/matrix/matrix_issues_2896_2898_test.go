package matrix

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	clitool "github.com/zqk-os/zqk/pkg/cli"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func executeMatrixCmdSplit(t *testing.T, args []string) (stdout string, stderr string, err error) {
	t.Helper()
	var outBuf, errBuf bytes.Buffer
	root := clitool.NewCommandBuilder("zqk").Build()
	root.PersistentFlags().StringP("format", "f", "", "Output format")
	root.AddCommand(NewMatrixCmd())
	root.SetOut(&outBuf)
	root.SetErr(&errBuf)
	root.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &outBuf))
	root.SetArgs(append([]string{"matrix"}, args...))
	err = root.Execute()
	return outBuf.String(), errBuf.String(), err
}

func TestMatrixIssue2896_ValidationAndPathContainment(t *testing.T) {
	parent := t.TempDir()
	projRoot := filepath.Join(parent, "proj")
	require.NoError(t, fileutil.MkdirAll(filepath.Join(projRoot, paths.ProjectDataDir), fileutil.StandardDirPerm))
	require.NoError(t, fileutil.MkdirAll(filepath.Join(projRoot, "src"), fileutil.StandardDirPerm))

	appFile := filepath.Join(projRoot, "src", "app.go")
	require.NoError(t, fileutil.WriteFile(appFile, []byte("package main\nfunc main() {}\n"), fileutil.StandardFilePerm))

	outsideFile := filepath.Join(parent, "outside.txt")
	require.NoError(t, fileutil.WriteFile(outsideFile, []byte("outside content\n"), fileutil.StandardFilePerm))

	escapeLink := filepath.Join(projRoot, "src", "escape.go")
	require.NoError(t, fileutil.Symlink(outsideFile, escapeLink))

	t.Setenv("ZQK_PROJECT_ROOT", projRoot)
	t.Chdir(projRoot)

	t.Run("stamp rejects bogus status", func(t *testing.T) {
		_, _, err := executeMatrixCmdSplit(t, []string{
			"stamp", "--file", "src/app.go", "--dimension", "HCODE", "--status", "bogus",
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "bogus")
		assert.Contains(t, err.Error(), "passed")
		assert.Contains(t, err.Error(), "failed")
		assert.Contains(t, err.Error(), "pending")
	})

	t.Run("stamp rejects bogus dimension", func(t *testing.T) {
		_, _, err := executeMatrixCmdSplit(t, []string{
			"stamp", "--file", "src/app.go", "--dimension", "BOGUS", "--status", "passed",
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "BOGUS")
		assert.Contains(t, err.Error(), "HCODE")
		assert.Contains(t, err.Error(), "DOCSIG")
	})

	t.Run("evaluate rejects bogus dimension", func(t *testing.T) {
		_, _, err := executeMatrixCmdSplit(t, []string{
			"evaluate", "--file", "src/app.go", "--dimension", "BOGUS", "--auto-mint=false",
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "BOGUS")
		assert.Contains(t, err.Error(), "HCODE")
		assert.Contains(t, err.Error(), "DOCSIG")
	})

	t.Run("evaluate rejects relative path outside project root", func(t *testing.T) {
		stdout, _, err := executeMatrixCmdSplit(t, []string{
			"evaluate", "--file", "../outside.txt", "--auto-mint=false",
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "outside project root")
		assert.NotContains(t, stdout, "Evidence SHA")
	})

	t.Run("evaluate rejects symlink pointing outside project root", func(t *testing.T) {
		stdout, _, err := executeMatrixCmdSplit(t, []string{
			"evaluate", "--file", "src/escape.go", "--auto-mint=false",
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "outside project root")
		assert.NotContains(t, stdout, "Evidence SHA")
	})

	t.Run("stamp rejects path outside project root", func(t *testing.T) {
		_, _, err := executeMatrixCmdSplit(t, []string{
			"stamp", "--file", "../outside.txt", "--dimension", "HCODE", "--status", "passed",
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "outside project root")
	})
}

func TestMatrixIssue2897_StdoutAndJSONParity(t *testing.T) {
	projRoot := t.TempDir()
	require.NoError(t, fileutil.MkdirAll(filepath.Join(projRoot, paths.ProjectDataDir), fileutil.StandardDirPerm))
	require.NoError(t, fileutil.MkdirAll(filepath.Join(projRoot, "src"), fileutil.StandardDirPerm))
	require.NoError(t, fileutil.WriteFile(filepath.Join(projRoot, "src", "app.go"), []byte("package main\nfunc main() {}\n"), fileutil.StandardFilePerm))

	t.Setenv("ZQK_PROJECT_ROOT", projRoot)
	t.Chdir(projRoot)

	t.Run("matrix dimensions table writes to stdout", func(t *testing.T) {
		stdout, stderr, err := executeMatrixCmdSplit(t, []string{"dimensions"})
		require.NoError(t, err)
		assert.Empty(t, stderr)
		assert.Contains(t, stdout, "HCODE")
	})

	t.Run("matrix dimensions -f json and -f yaml write to stdout", func(t *testing.T) {
		stdout, stderr, err := executeMatrixCmdSplit(t, []string{"dimensions", "-f", "json"})
		require.NoError(t, err)
		assert.Empty(t, stderr)
		var parsed []map[string]any
		require.NoError(t, json.Unmarshal([]byte(stdout), &parsed))
		assert.NotEmpty(t, parsed)

		stdoutY, stderrY, err := executeMatrixCmdSplit(t, []string{"dimensions", "-f", "yaml"})
		require.NoError(t, err)
		assert.Empty(t, stderrY)
		assert.Contains(t, stdoutY, "code: HCODE")
	})

	t.Run("matrix evaluate --json and table write to stdout", func(t *testing.T) {
		stdout, stderr, err := executeMatrixCmdSplit(t, []string{
			"evaluate", "--file", "src/app.go", "--json", "--auto-mint=false",
		})
		require.NoError(t, err)
		assert.Empty(t, stderr)
		var sc map[string]any
		require.NoError(t, json.Unmarshal([]byte(stdout), &sc))
		assert.Equal(t, "src/app.go", sc["file_path"])

		stdoutTbl, stderrTbl, err := executeMatrixCmdSplit(t, []string{
			"evaluate", "--file", "src/app.go", "--auto-mint=false",
		})
		require.NoError(t, err)
		assert.Empty(t, stderrTbl)
		assert.Contains(t, stdoutTbl, "File Verification Scorecard: src/app.go")
	})

	t.Run("matrix inventory writes to stdout and honors -f json / --json / -f yaml", func(t *testing.T) {
		stdout, stderr, err := executeMatrixCmdSplit(t, []string{"inventory"})
		require.NoError(t, err)
		assert.Empty(t, stderr)
		assert.Contains(t, stdout, "Global String Literal Inventory")

		stdoutJSON, stderrJSON, err := executeMatrixCmdSplit(t, []string{"inventory", "-f", "json"})
		require.NoError(t, err)
		assert.Empty(t, stderrJSON)
		var parsed map[string]any
		require.NoError(t, json.Unmarshal([]byte(stdoutJSON), &parsed))
		assert.Contains(t, parsed, "total_unique_literals")
		assert.Contains(t, parsed, "duplicate_count")

		stdoutFlagJSON, stderrFlagJSON, err := executeMatrixCmdSplit(t, []string{"inventory", "--json"})
		require.NoError(t, err)
		assert.Empty(t, stderrFlagJSON)
		var parsedFlag map[string]any
		require.NoError(t, json.Unmarshal([]byte(stdoutFlagJSON), &parsedFlag))
		assert.Contains(t, parsedFlag, "duplicates")

		stdoutYAML, stderrYAML, err := executeMatrixCmdSplit(t, []string{"inventory", "-f", "yaml"})
		require.NoError(t, err)
		assert.Empty(t, stderrYAML)
		var parsedYAML map[string]any
		require.NoError(t, yaml.Unmarshal([]byte(stdoutYAML), &parsedYAML))
		assert.Contains(t, parsedYAML, "total_unique_literals")
	})
}

func TestMatrixIssue2898_ReportUnknownNameFails(t *testing.T) {
	projRoot := t.TempDir()
	require.NoError(t, fileutil.MkdirAll(filepath.Join(projRoot, paths.ProjectDataDir), fileutil.StandardDirPerm))
	t.Setenv("ZQK_PROJECT_ROOT", projRoot)
	t.Chdir(projRoot)

	t.Run("named missing matrix exits non-zero in fresh project", func(t *testing.T) {
		_, _, err := executeMatrixCmdSplit(t, []string{"report", "--name", "nosuch"})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "nosuch")
	})

	t.Run("unnamed report in fresh project still warns and exits 0", func(t *testing.T) {
		_, stderr, err := executeMatrixCmdSplit(t, []string{"report"})
		require.NoError(t, err)
		assert.Contains(t, stderr, "Warning:")
	})
}
