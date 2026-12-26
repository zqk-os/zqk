package main

import (
	"bytes"
	"errors"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/execwrap"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

type failingShimWriter struct{}

func (failingShimWriter) Write(_ []byte) (int, error) {
	return 0, errors.New("simulated write failure")
}

func initTempGitRepoForShim(t *testing.T) string {
	t.Helper()
	repoDir := t.TempDir()

	runGit := func(args ...string) {
		t.Helper()
		cmd := execwrap.Command("git", args...)
		cmd.Dir = repoDir
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "git %v failed: %s", args, string(out))
	}

	runGit("init", "-b", "main")
	runGit("config", "user.name", "Shim Test")
	runGit("config", "user.email", "shim@test.internal")
	require.NoError(t, fileutil.WriteFile(filepath.Join(repoDir, "README.md"), []byte("# shim\n"), paths.FilePerm644))
	runGit("add", "README.md")
	runGit("commit", "-m", "initial")
	return repoDir
}

func TestShim_ArgParsingAndNilEnvBoundaries(t *testing.T) {
	t.Run("isGitCommit edge cases", func(t *testing.T) {
		assert.False(t, isGitCommit([]string{"--", "commit"}))
		assert.False(t, isGitCommit([]string{"-c", "user.name=tester"}))
		assert.False(t, isGitCommit([]string{"--no-pager"}))
		assert.True(t, isGitCommit([]string{"-C", t.TempDir(), "--no-pager", "commit"}))
	})

	t.Run("isGHPRCreate edge cases", func(t *testing.T) {
		assert.False(t, isGHPRCreate([]string{"--", "pr", "create"}))
		assert.False(t, isGHPRCreate([]string{"pr"}))
		assert.False(t, isGHPRCreate([]string{"-R", "org/repo", "issue", "create"}))
		assert.True(t, isGHPRCreate([]string{"-R", "org/repo", "--help", "pr", "create"}))
	})

	t.Run("nil getenv fallbacks across traceability, key resolution, and stamp", func(t *testing.T) {
		require.NoError(t, validateCommitTraceabilityWithEnv("", nil))

		_, err := resolveTrustedAgentPrivateKey("", "", nil)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "no trusted private key found")

		repoDir := initTempGitRepoForShim(t)
		stamp := generateCryptographicStampWithEnv(repoDir, nil)
		assert.Len(t, stamp, 64)
	})
}

func TestShim_FindRealBinarySelfSkipAndSymlinkLoop(t *testing.T) {
	execPath, err := fileutil.Executable()
	require.NoError(t, err)
	resolvedExec := execPath
	if evalPath, evalErr := filepath.EvalSymlinks(execPath); evalErr == nil {
		resolvedExec = evalPath
	}
	shimDir := filepath.Dir(resolvedExec)

	linkDir := t.TempDir()
	selfLink := filepath.Join(linkDir, "self-shim-bin")
	require.NoError(t, fileutil.Symlink(resolvedExec, selfLink))

	realDir := t.TempDir()
	realBin := filepath.Join(realDir, "self-shim-bin")
	require.NoError(t, fileutil.WriteFile(realBin, []byte("#!/bin/sh\necho real-ok\n"), paths.DirPerm755))

	pathValue := shimDir + string(fileutil.PathListSeparator) +
		linkDir + string(fileutil.PathListSeparator) +
		realDir
	t.Setenv(zqkenv.OSPath().Name(), pathValue)

	got := findRealBinary("self-shim-bin")
	assert.Equal(t, realBin, got)
}

func TestShim_RunShimWriterErrorsAndNilErrOut(t *testing.T) {
	binDir := t.TempDir()
	echoBin := filepath.Join(binDir, "shim-echo-probe")
	require.NoError(t, fileutil.WriteFile(echoBin, []byte("#!/bin/sh\necho probe-output\n"), paths.DirPerm755))

	origPath := zqkenv.OSPath().Get()
	t.Setenv(zqkenv.OSPath().Name(), binDir+string(fileutil.PathListSeparator)+origPath)

	t.Run("failing out and errOut writers swallow errors without failing exit code", func(t *testing.T) {
		env := map[string]string{
			zqkenv.DefaultBrandKey("SHIM_BYPASS_TRACEABILITY"): "1",
			zqkenv.BreakGlassReason().Name():                   "emergency break glass justification exceeding thirty runes cleanly",
		}
		code := runShim(
			[]string{"shim-echo-probe"},
			func(k string) string { return env[k] },
			failingShimWriter{},
			failingShimWriter{},
		)
		assert.Equal(t, 0, code)
	})

	t.Run("nil errOut defaults cleanly", func(t *testing.T) {
		var outBuf bytes.Buffer
		code := runShim([]string{"shim-echo-probe"}, func(string) string { return "" }, &outBuf, nil)
		assert.Equal(t, 0, code)
		assert.Contains(t, outBuf.String(), "probe-output")
	})
}

func TestShim_ValidateCommitTraceabilityStorageInitError(t *testing.T) {
	repoDir := initTempGitRepoForShim(t)
	// Place a regular file at .zqk so storage provider initialization fails deterministically.
	require.NoError(t, fileutil.WriteFile(filepath.Join(repoDir, ".zqk"), []byte("not-a-directory"), paths.FilePerm644))

	err := validateCommitTraceabilityWithEnv(repoDir, func(string) string { return "" })
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to initialize storage")
}
