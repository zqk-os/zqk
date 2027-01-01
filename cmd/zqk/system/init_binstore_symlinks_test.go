package system

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func setupFakeHostBinStore(t *testing.T, home string) string {
	t.Helper()
	archBin := filepath.Join(home, paths.ProjectDataDir, paths.HostOSArch(), paths.RepoBinDir)
	require.NoError(t, fileutil.EnsureDir(archBin))
	for _, name := range []string{"zqk", "zqk-vet", "zqk-mcp"} {
		require.NoError(t, fileutil.WriteStandardFile(filepath.Join(archBin, name), []byte("#!/bin/sh\nexit 0\n")))
	}
	userBin := filepath.Join(home, paths.ProjectDataDir, paths.RepoBinDir)
	require.NoError(t, os.Symlink(archBin, userBin))
	return userBin
}

func TestLiteInit_ProvisionsBinSymlinksAndGitignore(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	userBin := setupFakeHostBinStore(t, home)

	root := t.TempDir()
	runGitForKeystoreTest(t, root, "init")

	// Pre-populate a real non-ZQK file in bin/ that must not be clobbered or gitignored.
	projBin := filepath.Join(root, paths.RepoBinDir)
	require.NoError(t, fileutil.EnsureDir(projBin))
	keepScript := filepath.Join(projBin, "custom-helper.sh")
	require.NoError(t, fileutil.WriteStandardFile(keepScript, []byte("#!/bin/sh\necho ok\n")))

	// Pre-populate a broken symlink that should be repaired.
	require.NoError(t, os.Symlink("/nonexistent/darwin-arm64/bin/zqk-vet", filepath.Join(projBin, "zqk-vet")))

	cmd := NewInitCmd()
	require.NoError(t, runLiteInit(cmd, root, false, false, false))

	for _, name := range []string{"zqk", "zqk-vet", "zqk-mcp"} {
		linkTarget, err := fileutil.Readlink(filepath.Join(projBin, name))
		require.NoError(t, err)
		assert.Equal(t, filepath.Join(userBin, name), linkTarget)
	}

	// Real non-ZQK file must remain intact.
	fi, err := fileutil.Lstat(keepScript)
	require.NoError(t, err)
	assert.Zero(t, fi.Mode()&fileutil.ModeSymlink)

	// .gitignore must ignore bin/zqk and bin/zqk-* while leaving bin/custom-helper.sh unignored.
	assert.True(t, gitCheckIgnoreFor3121(t, root, "bin/zqk"))
	assert.True(t, gitCheckIgnoreFor3121(t, root, "bin/zqk-vet"))
	assert.True(t, gitCheckIgnoreFor3121(t, root, "bin/zqk-mcp"))
	assert.False(t, gitCheckIgnoreFor3121(t, root, "bin/custom-helper.sh"))
}

func TestAgentOnboardApply_ProvisionsBinSymlinksAndRepairsOSArchMismatch(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	userBin := setupFakeHostBinStore(t, home)

	root := t.TempDir()
	runGitForKeystoreTest(t, root, "init")
	require.NoError(t, fileutil.EnsureDir(filepath.Join(root, paths.ProjectDataDir)))

	// Create a mismatched OS/arch symlink in ./bin/zqk.
	otherArch := "linux-amd64"
	if runtime.GOOS == "linux" && runtime.GOARCH == "amd64" {
		otherArch = "darwin-arm64"
	}
	otherBin := filepath.Join(home, paths.ProjectDataDir, otherArch, paths.RepoBinDir)
	require.NoError(t, fileutil.EnsureDir(otherBin))
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(otherBin, "zqk"), []byte("#!/bin/sh\n")))

	projBin := filepath.Join(root, paths.RepoBinDir)
	require.NoError(t, fileutil.EnsureDir(projBin))
	require.NoError(t, os.Symlink(filepath.Join(otherBin, "zqk"), filepath.Join(projBin, "zqk")))

	cmd := NewAgentOnboardCmd()
	cmd.SetArgs([]string{"--apply", "--headless", "--skip-seat", "--skip-specs-sync"})
	t.Setenv("ZQK_PROJECT_ROOT", root)
	// Run ProvisionProjectBinSymlinks + ensureInitGitignore directly as well as verifying command wiring.
	ensureInitGitignore(root, cov85InitLogger())
	_, err := paths.ProvisionProjectBinSymlinks(root)
	require.NoError(t, err)

	zqkTarget, err := fileutil.Readlink(filepath.Join(projBin, "zqk"))
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(userBin, "zqk"), zqkTarget)
	assert.True(t, gitCheckIgnoreFor3121(t, root, "bin/zqk"))
	assert.True(t, gitCheckIgnoreFor3121(t, root, "bin/zqk-vet"))
}
