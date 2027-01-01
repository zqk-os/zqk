package app

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestRootPersistentPreRunE_RepairsMismatchedProjectBinSymlinksOnStartup(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	archBin := filepath.Join(home, paths.ProjectDataDir, paths.HostOSArch(), paths.RepoBinDir)
	require.NoError(t, fileutil.EnsureDir(archBin))
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(archBin, "zqk"), []byte("#!/bin/sh\nexit 0\n")))
	userBin := filepath.Join(home, paths.ProjectDataDir, paths.RepoBinDir)
	require.NoError(t, os.Symlink(archBin, userBin))

	proj := t.TempDir()
	require.NoError(t, fileutil.EnsureDir(filepath.Join(proj, paths.ProjectDataDir, paths.ProcessSubdir)))
	t.Setenv("ZQK_PROJECT_ROOT", proj)

	otherArch := "linux-amd64"
	if runtime.GOOS == "linux" && runtime.GOARCH == "amd64" {
		otherArch = "darwin-arm64"
	}
	otherBin := filepath.Join(home, paths.ProjectDataDir, otherArch, paths.RepoBinDir)
	require.NoError(t, fileutil.EnsureDir(otherBin))
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(otherBin, "zqk"), []byte("#!/bin/sh\n")))

	projBin := filepath.Join(proj, paths.RepoBinDir)
	require.NoError(t, fileutil.EnsureDir(projBin))
	require.NoError(t, os.Symlink(filepath.Join(otherBin, "zqk"), filepath.Join(projBin, "zqk")))

	origWd, err := os.Getwd()
	require.NoError(t, err)
	require.NoError(t, os.Chdir(proj))
	t.Cleanup(func() {
		_ = os.Chdir(origWd)
	})

	cmd := &cobra.Command{Use: "status"}
	require.NoError(t, rootPersistentPreRunE(cmd, nil))

	repairedTarget, err := fileutil.Readlink(filepath.Join(projBin, "zqk"))
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(userBin, "zqk"), repairedTarget)
}
