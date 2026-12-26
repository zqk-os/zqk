package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestCoverageElevation_RunMain_AbsPathFailure(t *testing.T) {
	origAbs := vetAbsPath
	t.Cleanup(func() { vetAbsPath = origAbs })
	vetAbsPath = func(string) (string, error) {
		return "", errors.New("simulated abs root error")
	}

	var stdout, stderr bytes.Buffer
	code := runMain([]string{"--root", "relative/path"}, &stdout, &stderr)
	assert.Equal(t, 2, code)
	assert.Empty(t, stdout.String())
	assert.Contains(t, stderr.String(), "zqk-vet: resolve root relative/path: simulated abs root error")
}

func TestCoverageElevation_RunMain_EnableStudioPackToolsFailure(t *testing.T) {
	origEnable := vetEnableStudioPackTools
	t.Cleanup(func() { vetEnableStudioPackTools = origEnable })
	vetEnableStudioPackTools = func() error {
		return errors.New("simulated studio env failure")
	}

	tempDir := t.TempDir()
	var stdout, stderr bytes.Buffer
	code := runMain([]string{"--root", tempDir, "--suite", "hygiene"}, &stdout, &stderr)
	assert.Equal(t, 2, code)
	assert.Empty(t, stdout.String())
	assert.Contains(t, stderr.String(), "zqk-vet: enable studio pack tools: simulated studio env failure")
}

func TestCoverageElevation_Main_ExitHookBoundary(t *testing.T) {
	origExit := vetExit
	origArgs := os.Args
	origStdout := os.Stdout
	origStderr := os.Stderr
	t.Cleanup(func() {
		vetExit = origExit
		os.Args = origArgs
		os.Stdout = origStdout
		os.Stderr = origStderr
	})

	tmpDir := t.TempDir()
	outPath := filepath.Join(tmpDir, "stdout.txt")
	errPath := filepath.Join(tmpDir, "stderr.txt")

	runCapturedMain := func(args []string) (int, string, string) {
		outFile, err := fileutil.OpenFile(outPath, os.O_CREATE|os.O_TRUNC|os.O_RDWR, fileutil.StandardFilePerm)
		require.NoError(t, err)
		errFile, err := fileutil.OpenFile(errPath, os.O_CREATE|os.O_TRUNC|os.O_RDWR, fileutil.StandardFilePerm)
		require.NoError(t, err)

		gotCode := -1
		vetExit = func(code int) { gotCode = code }
		os.Args = args
		os.Stdout = outFile
		os.Stderr = errFile

		main()

		os.Stdout = origStdout
		os.Stderr = origStderr
		require.NoError(t, outFile.Close())
		require.NoError(t, errFile.Close())

		outBytes, err := fileutil.ReadFile(outPath)
		require.NoError(t, err)
		errBytes, err := fileutil.ReadFile(errPath)
		require.NoError(t, err)
		return gotCode, string(outBytes), string(errBytes)
	}

	code, stdout, stderr := runCapturedMain([]string{"zqk-vet", "--help"})
	assert.Equal(t, 0, code)
	assert.Empty(t, stdout)
	assert.Contains(t, stderr, "Usage of zqk-vet")

	code, stdout, stderr = runCapturedMain([]string{"zqk-vet", "--unknown-boundary-flag"})
	assert.Equal(t, 2, code)
	assert.Empty(t, stdout)
	assert.Contains(t, stderr, "flag provided but not defined")
}
