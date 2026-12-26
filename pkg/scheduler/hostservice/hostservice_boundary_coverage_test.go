package hostservice

import (
	"errors"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/brand"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func withHostServiceSeamsReset(t *testing.T) {
	t.Helper()
	origGOOS := hostGOOS
	origExec := currentExecutable
	origTesting := isTestingProcess
	t.Cleanup(func() {
		hostGOOS = origGOOS
		currentExecutable = origExec
		isTestingProcess = origTesting
		launchctlRunner = nil
		systemctlRunner = nil
	})
}

func TestHostService_BestEffortAndLiveDisableBoundaries(t *testing.T) {
	withHostServiceSeamsReset(t)

	// 1. isHostServiceLiveDisabled evaluates env toggle and false branch outside testing process.
	isTestingProcess = func() bool { return false }
	t.Setenv("ZQK_DISABLE_HOSTSERVICE_MUTATION", "1")
	assert.True(t, isHostServiceLiveDisabled())

	t.Setenv("ZQK_DISABLE_HOSTSERVICE_MUTATION", "")
	assert.False(t, isHostServiceLiveDisabled())
	isTestingProcess = func() bool { return true }

	// 2. resolveUserHomeDir returns empty string when HOME is unset.
	t.Setenv("HOME", "")
	assert.Empty(t, resolveUserHomeDir())

	// 3. removeFileBestEffort logs non-ENOENT error on non-empty directory.
	nonEmptyDir := filepath.Join(t.TempDir(), "non-empty")
	require.NoError(t, fileutil.MkdirAll(nonEmptyDir, paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(filepath.Join(nonEmptyDir, "child.txt"), []byte("x"), paths.FilePerm644))
	removeFileBestEffort(nonEmptyDir)
	assert.True(t, fileutil.Exists(nonEmptyDir))

	// 4. symlinkBestEffort logs error when destination already exists.
	existingTarget := filepath.Join(t.TempDir(), "existing.txt")
	require.NoError(t, fileutil.WriteFile(existingTarget, []byte("x"), paths.FilePerm644))
	symlinkBestEffort(existingTarget, existingTarget)

	// 5. runSystemctlBestEffort logs error when systemctlRunner fails.
	systemctlRunner = func(args ...string) ([]byte, error) {
		return nil, errors.New("systemctl failed")
	}
	runSystemctlBestEffort("--user", "daemon-reload")

	// 6. setEntryDesiredStateBestEffort logs error when entry is missing.
	setupAdversarialHome(t)
	setEntryDesiredStateBestEffort("missing-root-id", DesiredStateDisabled)
}

func TestHostService_PlatformDispatchAndNonDarwinBoundaries(t *testing.T) {
	withHostServiceSeamsReset(t)
	setupAdversarialHome(t)

	// 1. NewAdapter dispatches across darwin, linux, windows, and unsupported OS.
	hostGOOS = func() string { return "darwin" }
	assert.IsType(t, DarwinAdapter{}, NewAdapter())

	hostGOOS = func() string { return "linux" }
	assert.IsType(t, LinuxAdapter{}, NewAdapter())

	hostGOOS = func() string { return "windows" }
	assert.IsType(t, WindowsStubAdapter{}, NewAdapter())

	hostGOOS = func() string { return "freebsd" }
	assert.Equal(t, UnsupportedAdapter{GOOS: "freebsd"}, NewAdapter())

	// 2. UninstallRoot propagates adapter.Uninstall error (windows stub adapter).
	projDir := t.TempDir()
	rootID := RootID(projDir)
	require.NoError(t, SaveRegistry(&Registry{
		Entries: []Entry{{
			RootID:       rootID,
			AbsRoot:      projDir,
			UnitLabel:    UnitLabel(rootID),
			DesiredState: DesiredStateEnabled,
		}},
	}))
	hostGOOS = func() string { return "windows" }
	err := UninstallRoot(rootID)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "Windows host service backend not implemented")

	// 3. readLaunchAgentPlists returns nil on non-darwin when ZQK_LAUNCH_AGENTS_DIR is unset.
	hostGOOS = func() string { return "linux" }
	t.Setenv("ZQK_LAUNCH_AGENTS_DIR", "")
	plists, plistErr := readLaunchAgentPlists()
	require.NoError(t, plistErr)
	assert.Nil(t, plists)

	// 4. inspectLaunchAgent returns unsupported OS on non-darwin when launchctlRunner is nil.
	launchctlRunner = nil
	pid, running, details := inspectLaunchAgent("com.zqk.mesh.night-duty")
	assert.Equal(t, 0, pid)
	assert.False(t, running)
	assert.Equal(t, "unsupported OS", details)

	// 5. RefuseMeshSeatWorkerRoot rejects embedded /tmp/ATK- path outside /tmp prefix.
	atkErr := RefuseMeshSeatWorkerRoot("/opt/sandbox/tmp/ATK-99999/repo")
	require.Error(t, atkErr)
	assert.Contains(t, atkErr.Error(), "ATK temp root")

	// Restore real GOOS for sanity check.
	hostGOOS = func() string { return runtime.GOOS }
}

func TestHostService_ResolveBinaryAndRoleSymlinkFallbacks(t *testing.T) {
	withHostServiceSeamsReset(t)

	// 1. ResolveDaemonBinary finds adjacent role binary next to running executable.
	exeDir := t.TempDir()
	fakeExe := createAdversarialExecutable(t, exeDir, brand.ExecutableName())
	roleNames := brand.RoleDifferentiatorNames("sched")
	require.NotEmpty(t, roleNames)
	adjacentRoleBin := createAdversarialExecutable(t, exeDir, roleNames[0])

	currentExecutable = func() (string, error) { return fakeExe, nil }
	emptyRoot := t.TempDir()
	assert.Equal(t, adjacentRoleBin, ResolveDaemonBinary(emptyRoot, "sched"))

	// 2. ResolveDaemonBinary falls back cleanly when Executable() fails.
	currentExecutable = func() (string, error) { return "", errors.New("exe unavailable") }
	assert.Equal(t, roleNames[0], ResolveDaemonBinary(emptyRoot, "sched"))
	assert.Equal(t, brand.ExecutableName(), ResolveDaemonBinary(emptyRoot, ""))

	// 3. EnsureAllServiceRoleSymlinks fails when Executable() fails and PATH has no binary.
	t.Setenv("PATH", t.TempDir())
	errNoBin := EnsureAllServiceRoleSymlinks(emptyRoot)
	require.Error(t, errNoBin)
	assert.Contains(t, errNoBin.Error(), "could not determine target binary")

	// 4. EnsureAllServiceRoleSymlinks falls back to exec.LookPath when Executable() fails.
	pathDir := t.TempDir()
	createAdversarialExecutable(t, pathDir, brand.ExecutableName())
	t.Setenv("PATH", pathDir)
	lookPathRoot := t.TempDir()
	require.NoError(t, EnsureAllServiceRoleSymlinks(lookPathRoot))
	assert.True(t, fileutil.Exists(filepath.Join(lookPathRoot, "bin", roleNames[0])))

	// 5. Relative projectRoot exercises non-absolute binDir normalization in both symlink helpers.
	origCwd, cwdErr := fileutil.Getwd()
	require.NoError(t, cwdErr)
	workDir := t.TempDir()
	extBin := createAdversarialExecutable(t, workDir, "standalone-bin")
	require.NoError(t, fileutil.Chdir(workDir))
	t.Cleanup(func() {
		if chdirErr := fileutil.Chdir(origCwd); chdirErr != nil {
			t.Errorf("restore cwd %q: %v", origCwd, chdirErr)
		}
	})

	linkPath, relErr := EnsureServiceRoleSymlink("rel-proj-single", "sched", extBin)
	require.NoError(t, relErr)
	assert.NotEmpty(t, linkPath)

	require.NoError(t, EnsureAllServiceRoleSymlinks("rel-proj-all", extBin))

	// 6. ensureBaseBinarySymlink is a no-op when absTarget equals baseInBin.
	binDir := filepath.Join(workDir, "same-bin")
	baseBin := filepath.Join(binDir, brand.ExecutableName())
	ensureBaseBinarySymlink(binDir, baseBin, baseBin)
	assert.False(t, fileutil.Exists(baseBin))
}
