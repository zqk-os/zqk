package paths

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestResolveHostBinDir_PrefersUserBinAndFallsBackToOSArch(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	// 1. Neither exists -> graceful ("", false)
	got, ok := ResolveHostBinDir()
	assert.False(t, ok)
	assert.Empty(t, got)

	// 2. Only ~/.zqk/<os>-<arch>/bin/zqk exists -> returns arch dir
	archBin := filepath.Join(home, ProjectDataDir, HostOSArch(), RepoBinDir)
	require.NoError(t, fileutil.EnsureDir(archBin))
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(archBin, "zqk"), []byte("#!/bin/sh\n")))

	got, ok = ResolveHostBinDir()
	assert.True(t, ok)
	assert.Equal(t, archBin, got)

	// 3. ~/.zqk/bin points to a mismatched OS/arch -> falls back to current ~/.zqk/<os>-<arch>/bin
	otherArch := "linux-amd64"
	if HostOSArch() == "linux-amd64" {
		otherArch = "darwin-arm64"
	}
	otherBin := filepath.Join(home, ProjectDataDir, otherArch, RepoBinDir)
	require.NoError(t, fileutil.EnsureDir(otherBin))
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(otherBin, "zqk"), []byte("#!/bin/sh\n")))
	userBin := filepath.Join(home, ProjectDataDir, RepoBinDir)
	require.NoError(t, os.Symlink(otherBin, userBin))

	got, ok = ResolveHostBinDir()
	assert.True(t, ok)
	assert.Equal(t, archBin, got)

	// 4. ~/.zqk/bin points to matching OS/arch -> prefers ~/.zqk/bin
	require.NoError(t, os.Remove(userBin))
	require.NoError(t, os.Symlink(archBin, userBin))

	got, ok = ResolveHostBinDir()
	assert.True(t, ok)
	assert.Equal(t, userBin, got)
}

func TestProvisionAndRepairProjectBinSymlinks(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	// Graceful when ~/.zqk/bin/zqk does not exist yet
	emptyProj := t.TempDir()
	res, err := ProvisionProjectBinSymlinks(emptyProj)
	require.NoError(t, err)
	assert.Empty(t, res.HostBinDir)
	assert.Empty(t, res.Provisioned)

	// Set up ~/.zqk/<os>-<arch>/bin and ~/.zqk/bin -> ~/.zqk/<os>-<arch>/bin
	archBin := filepath.Join(home, ProjectDataDir, HostOSArch(), RepoBinDir)
	require.NoError(t, fileutil.EnsureDir(archBin))
	for _, name := range []string{"zqk", "zqk-vet", "zqk-sched", "unrelated-tool"} {
		require.NoError(t, fileutil.WriteStandardFile(filepath.Join(archBin, name), []byte("#!/bin/sh\n")))
	}
	userBin := filepath.Join(home, ProjectDataDir, RepoBinDir)
	require.NoError(t, os.Symlink(archBin, userBin))

	proj := t.TempDir()
	projBin := filepath.Join(proj, RepoBinDir)
	require.NoError(t, fileutil.EnsureDir(projBin))

	// Real non-ZQK and real ZQK files must never be clobbered
	realCustom := filepath.Join(projBin, "deploy.sh")
	realZqkExtra := filepath.Join(projBin, "zqk-custom")
	require.NoError(t, fileutil.WriteStandardFile(realCustom, []byte("#!/bin/sh\necho keep\n")))
	require.NoError(t, fileutil.WriteStandardFile(realZqkExtra, []byte("#!/bin/sh\necho keep-zqk\n")))

	// Broken symlink and mismatched OS/arch symlink should be repaired
	brokenVet := filepath.Join(projBin, "zqk-vet")
	require.NoError(t, os.Symlink("/nonexistent/old/zqk-vet", brokenVet))

	otherArch := "linux-amd64"
	if runtime.GOOS == "linux" && runtime.GOARCH == "amd64" {
		otherArch = "darwin-arm64"
	}
	otherBin := filepath.Join(home, ProjectDataDir, otherArch, RepoBinDir)
	require.NoError(t, fileutil.EnsureDir(otherBin))
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(otherBin, "zqk-sched"), []byte("#!/bin/sh\n")))
	mismatchedSched := filepath.Join(projBin, "zqk-sched")
	require.NoError(t, os.Symlink(filepath.Join(otherBin, "zqk-sched"), mismatchedSched))

	res, err = ProvisionProjectBinSymlinks(proj)
	require.NoError(t, err)
	assert.Equal(t, userBin, res.HostBinDir)

	// ./bin/zqk provisioned pointing to ~/.zqk/bin/zqk
	zqkLink, err := fileutil.Readlink(filepath.Join(projBin, "zqk"))
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(userBin, "zqk"), zqkLink)

	// Broken zqk-vet and mismatched zqk-sched repaired to ~/.zqk/bin/...
	vetLink, err := fileutil.Readlink(brokenVet)
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(userBin, "zqk-vet"), vetLink)

	schedLink, err := fileutil.Readlink(mismatchedSched)
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(userBin, "zqk-sched"), schedLink)

	// Unrelated tool in ~/.zqk/bin was not symlinked
	assert.False(t, fileutil.Exists(filepath.Join(projBin, "unrelated-tool")))

	// Real files were not clobbered
	fiCustom, err := fileutil.Lstat(realCustom)
	require.NoError(t, err)
	assert.Zero(t, fiCustom.Mode()&fileutil.ModeSymlink)
	fiExtra, err := fileutil.Lstat(realZqkExtra)
	require.NoError(t, err)
	assert.Zero(t, fiExtra.Mode()&fileutil.ModeSymlink)

	// Startup repair: replace ./bin/zqk with a stale foreign-home symlink and verify RepairProjectBinSymlinksOnStartup fixes it
	require.NoError(t, os.Remove(filepath.Join(projBin, "zqk")))
	require.NoError(t, os.Symlink(filepath.Join(otherBin, "zqk"), filepath.Join(projBin, "zqk")))

	require.NoError(t, RepairProjectBinSymlinksOnStartup(proj))
	repairedZqk, err := fileutil.Readlink(filepath.Join(projBin, "zqk"))
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(userBin, "zqk"), repairedZqk)
}
