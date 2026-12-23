package hostservice

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/brand"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func withRunnersReset(t *testing.T) {
	t.Helper()
	t.Cleanup(func() {
		launchctlRunner = nil
		systemctlRunner = nil
	})
}

func TestHostService_DarwinInstallAndStopBoundaries(t *testing.T) {
	withRunnersReset(t)

	// 1. Blocked LaunchAgents dir fails DarwinAdapter.Install.
	home1 := setupAdversarialHome(t)
	libDir := filepath.Join(home1, "Library")
	require.NoError(t, fileutil.MkdirAll(libDir, paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(filepath.Join(libDir, "LaunchAgents"), []byte("blocker"), paths.FilePerm644))

	adapter := DarwinAdapter{}
	entry1 := Entry{AbsRoot: t.TempDir(), UnitLabel: "com.zqk.darwin.blocked.la", BinaryRef: "/bin/zqk"}
	err := adapter.Install(entry1)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "mkdir LaunchAgents")

	// 2. Blocked project logs dir fails DarwinAdapter.Install.
	setupAdversarialHome(t)
	blockedProj := t.TempDir()
	require.NoError(t, fileutil.WriteFile(filepath.Join(blockedProj, paths.ProjectDataDir), []byte("blocker"), paths.FilePerm644))
	err = adapter.Install(Entry{AbsRoot: blockedProj, UnitLabel: "com.zqk.darwin.blocked.logs", BinaryRef: "/bin/zqk"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "mkdir scheduler service logs")

	// 3. Directory at plist target path fails WriteFile in DarwinAdapter.Install.
	home3 := setupAdversarialHome(t)
	entry3 := Entry{AbsRoot: t.TempDir(), UnitLabel: "com.zqk.darwin.dirplist", BinaryRef: "/bin/zqk"}
	plistDir := filepath.Join(home3, "Library", "LaunchAgents", entry3.UnitLabel+".plist")
	require.NoError(t, fileutil.MkdirAll(plistDir, paths.DirPerm755))
	err = adapter.Install(entry3)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "write LaunchAgent plist")

	// 4. Stop with existing plist when bootout(domain, plist) fails falls back to bootout(target)+unload.
	setupAdversarialHome(t)
	entry4 := Entry{AbsRoot: t.TempDir(), UnitLabel: "com.zqk.darwin.stopfallback", BinaryRef: "/bin/zqk"}
	require.NoError(t, adapter.Install(entry4))

	var calls []string
	launchctlRunner = func(args ...string) ([]byte, error) {
		joined := strings.Join(args, " ")
		calls = append(calls, joined)
		if len(args) == 3 && args[0] == "bootout" {
			return nil, errors.New("bootout domain plist failed")
		}
		if len(args) >= 1 && args[0] == "print" {
			return nil, errors.New("not loaded")
		}
		return []byte("ok"), nil
	}
	require.NoError(t, adapter.Stop(entry4))
	assert.True(t, strings.Contains(strings.Join(calls, "\n"), "unload -w"))

	// 5. Stop without existing plist hits direct bootout(target) branch.
	entry5 := Entry{AbsRoot: t.TempDir(), UnitLabel: "com.zqk.darwin.noplist"}
	calls = nil
	require.NoError(t, adapter.Stop(entry5))
	assert.True(t, strings.Contains(strings.Join(calls, "\n"), "bootout gui/"))
}

func TestHostService_LinuxInstallAndCommandGuards(t *testing.T) {
	withRunnersReset(t)
	adapter := LinuxAdapter{}

	// 1. Blocked ~/.config fails LinuxAdapter.Install mkdir.
	home1 := setupAdversarialHome(t)
	require.NoError(t, fileutil.WriteFile(filepath.Join(home1, ".config"), []byte("blocker"), paths.FilePerm644))
	err := adapter.Install(Entry{AbsRoot: t.TempDir(), UnitLabel: "com.zqk.linux.blocked", BinaryRef: "/bin/zqk"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "mkdir systemd user units")

	// 2. Directory at unit path fails WriteFile in LinuxAdapter.Install.
	setupAdversarialHome(t)
	entry2 := Entry{AbsRoot: t.TempDir(), UnitLabel: "com.zqk.linux.dirunit", BinaryRef: "/bin/zqk"}
	require.NoError(t, fileutil.MkdirAll(adapter.unitPath(entry2), paths.DirPerm755))
	err = adapter.Install(entry2)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "write systemd unit")

	// 3. Direct systemctlCmd / systemctlOutput safety guards suppress live execution in tests.
	systemctlRunner = nil
	require.NoError(t, systemctlCmd("--user", "daemon-reload"))
	out, outErr := systemctlOutput("--user", "is-active", "test.service")
	require.NoError(t, outErr)
	assert.Equal(t, "inactive", string(out))
}

func TestHostService_HomeMissingAndRegistryErrorBoundaries(t *testing.T) {
	withRunnersReset(t)

	// 1. Empty HOME causes RegistryPath, LoadRegistry, SaveRegistry, LaunchAgentsDir, readLaunchAgentPlists to fail closed.
	t.Setenv("HOME", "")
	t.Setenv("ZQK_LAUNCH_AGENTS_DIR", "")
	_, pathErr := RegistryPath()
	require.Error(t, pathErr)
	_, loadErr := LoadRegistry()
	require.Error(t, loadErr)
	require.Error(t, SaveRegistry(&Registry{}))
	_, laErr := LaunchAgentsDir()
	require.Error(t, laErr)
	_, plistErr := readLaunchAgentPlists()
	if runtime.GOOS == "darwin" {
		require.Error(t, plistErr)
	} else {
		require.NoError(t, plistErr)
	}

	// 2. Corrupt registry.json fails closed across every mutator and query path.
	setupAdversarialHome(t)
	regPath, err := RegistryPath()
	require.NoError(t, err)
	createAdversarialPIDFile(t, regPath, "{invalid-json")

	_, instErr := InstallRoot(t.TempDir())
	require.Error(t, instErr)
	_, stateErr := SetEntryDesiredState("any-id", DesiredStateDisabled)
	require.Error(t, stateErr)
	_, gcErr := GC()
	require.Error(t, gcErr)
	require.Error(t, UninstallRoot("any-id"))
	_, resErr := ResolveEntry("any-id")
	require.Error(t, resErr)
	_, orphErr := Orphans()
	require.Error(t, orphErr)

	// 3. Directory at registry.json.tmp fails SaveRegistry, SetEntryDesiredState, and GC.
	validRoot := t.TempDir()
	validID := RootID(validRoot)
	require.NoError(t, SaveRegistry(&Registry{
		Entries: []Entry{{RootID: validID, AbsRoot: validRoot, UnitLabel: UnitLabel(validID), InstalledAt: time.Now().UTC(), DesiredState: DesiredStateEnabled}},
	}))
	require.NoError(t, fileutil.MkdirAll(regPath+".tmp", paths.DirPerm755))

	require.Error(t, SaveRegistry(&Registry{}))
	_, mutSaveErr := SetEntryDesiredState(validID, DesiredStateDisabled)
	require.Error(t, mutSaveErr)
	_, gcSaveErr := GC()
	require.Error(t, gcSaveErr)
	require.NoError(t, fileutil.RemoveAll(regPath+".tmp"))

	// 4. Rebind fails closed when adapter.Install fails.
	failRunner := func(args ...string) ([]byte, error) { return nil, errors.New("exec failed") }
	launchctlRunner = failRunner
	systemctlRunner = failRunner
	_, rebindErr := Rebind(validID, t.TempDir())
	require.Error(t, rebindErr)
}

func TestHostService_ResolveEntryRelativeAndRoleSymlinkBoundaries(t *testing.T) {
	setupAdversarialHome(t)

	// 1. ResolveEntry via relative path hits RootID(abs) and FindByAbsRoot(abs) fallback branches.
	cwd, err := os.Getwd()
	require.NoError(t, err)
	rootA := t.TempDir()
	rootB := t.TempDir()
	idA := RootID(rootA)

	require.NoError(t, SaveRegistry(&Registry{
		Entries: []Entry{
			{RootID: idA, AbsRoot: "/different/canonical/path", UnitLabel: UnitLabel(idA), DesiredState: DesiredStateEnabled},
			{RootID: "custom-non-hash-id", AbsRoot: rootB, UnitLabel: UnitLabel("custom-non-hash-id"), DesiredState: DesiredStateEnabled},
		},
	}))

	relA, relErrA := filepath.Rel(cwd, rootA)
	require.NoError(t, relErrA)
	gotA, errA := ResolveEntry(relA)
	require.NoError(t, errA)
	assert.Equal(t, idA, gotA.RootID)

	relB, relErrB := filepath.Rel(cwd, rootB)
	require.NoError(t, relErrB)
	gotB, errB := ResolveEntry(relB)
	require.NoError(t, errB)
	assert.Equal(t, "custom-non-hash-id", gotB.RootID)

	// 2. EnsureServiceRoleSymlink fails closed when projectRoot/bin is a regular file.
	symRoot := t.TempDir()
	extDir := t.TempDir()
	extBin1 := createAdversarialExecutable(t, extDir, "ext-bin-1")
	extBin2 := createAdversarialExecutable(t, extDir, "ext-bin-2")

	require.NoError(t, fileutil.WriteFile(filepath.Join(symRoot, "bin"), []byte("not-a-dir"), paths.FilePerm644))
	_, symErr := EnsureServiceRoleSymlink(symRoot, "sched", extBin1)
	require.Error(t, symErr)

	// 3. EnsureAllServiceRoleSymlinks fails closed when projectRoot/bin is a regular file.
	blockedBinRoot := t.TempDir()
	require.NoError(t, fileutil.WriteFile(filepath.Join(blockedBinRoot, "bin"), []byte("not-a-dir"), paths.FilePerm644))
	require.Error(t, EnsureAllServiceRoleSymlinks(blockedBinRoot, extBin1))

	// 4. Relative base symlink inside bin/ is resolved and re-pointed cleanly.
	relSymRoot := t.TempDir()
	binDir := filepath.Join(relSymRoot, "bin")
	require.NoError(t, fileutil.MkdirAll(binDir, paths.DirPerm755))
	relTarget, relErr := filepath.Rel(binDir, extBin1)
	require.NoError(t, relErr)
	require.NoError(t, os.Symlink(relTarget, filepath.Join(binDir, brand.ExecutableName())))
	require.NoError(t, EnsureAllServiceRoleSymlinks(relSymRoot, extBin2))
}

func TestHostService_MeshAndMCPPWGCBoundaries(t *testing.T) {
	setupAdversarialHome(t)

	// Label parse & root refusal boundaries.
	assert.False(t, ParseMCPDaemonLabel(LegacyMCPDaemonUnitLabel()+".not-valid-hex").Valid)
	assert.False(t, ParseMeshSeatWorkerLabel("com."+brand.ExecutableName()+".mesh.seat-worker.").Valid)
	require.Error(t, RefuseMeshSeatWorkerRoot("/tmp/ATK-99999/repo"))
	require.Error(t, RefuseMeshSeatWorkerRoot("/nonexistent-zqk-seat-root-plan79"))

	// Non-ancestor PID in scheduler.pid is permitted by refuseIfCallerDescendsFromUnit.
	supRoot := t.TempDir()
	supPID := filepath.Join(supRoot, paths.ProjectDataDir, paths.SchedulerDir, paths.SchedulerPIDFile)
	createAdversarialPIDFile(t, supPID, "999999999\n")
	require.NoError(t, refuseIfCallerDescendsFromUnit(Entry{AbsRoot: supRoot, UnitLabel: "com.zqk.test"}))

	// ZQK_LAUNCH_AGENTS_DIR pointing to a regular file fails closed across GC paths.
	fileLA := filepath.Join(t.TempDir(), "not-a-dir")
	require.NoError(t, fileutil.WriteFile(fileLA, []byte("x"), paths.FilePerm644))
	t.Setenv("ZQK_LAUNCH_AGENTS_DIR", fileLA)
	_, zErr := GCMeshSeatWorkerZombies()
	require.Error(t, zErr)
	_, mcpErr := GCLegacyHostGlobalMCPAndPW()
	require.Error(t, mcpErr)
	_, gcErr := GC()
	require.Error(t, gcErr)

	// ZQK_LAUNCH_AGENTS_DIR with subdir, non-plist file, missing-WD plist, and ATK-root plist.
	laDir := t.TempDir()
	t.Setenv("ZQK_LAUNCH_AGENTS_DIR", laDir)
	require.NoError(t, fileutil.MkdirAll(filepath.Join(laDir, "nested-dir"), paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(filepath.Join(laDir, "README.txt"), []byte("ignore"), paths.FilePerm644))

	noWDLabel := MeshSeatWorkerUnitLabel("0123456789abcdef", "seat-nowd")
	atkLabel := MeshSeatWorkerUnitLabel("fedcba9876543210", "seat-atk")
	require.NoError(t, fileutil.WriteFile(filepath.Join(laDir, noWDLabel+".plist"), []byte("<plist><dict/></plist>"), paths.FilePerm644))
	atkPlist := "<plist><dict><key>WorkingDirectory</key><string>/tmp/ATK-777/repo</string></dict></plist>"
	require.NoError(t, fileutil.WriteFile(filepath.Join(laDir, atkLabel+".plist"), []byte(atkPlist), paths.FilePerm644))

	removed, err := GCMeshSeatWorkerZombies()
	require.NoError(t, err)
	reasons := make(map[string]string, len(removed))
	for _, r := range removed {
		reasons[r.Label] = r.Reason
	}
	assert.Equal(t, "missing_working_directory", reasons[noWDLabel])
	assert.Equal(t, "ephemeral_or_invalid_root", reasons[atkLabel])
}

func TestHostService_WranglerStatusAndStartBoundaries(t *testing.T) {
	withRunnersReset(t)
	setupAdversarialHome(t)

	// 1. Unregistered root with live PID files reports scheduler and mcp-daemon active via pidfile.
	pidRoot := t.TempDir()
	selfPID := strconv.Itoa(os.Getpid()) + "\n"
	createAdversarialPIDFile(t, filepath.Join(pidRoot, paths.ProjectDataDir, paths.StateDir, "scheduler.pid"), selfPID)
	createAdversarialPIDFile(t, filepath.Join(pidRoot, paths.ProjectDataDir, "mcp", "daemon-8443.pid"), selfPID)

	launchctlRunner = func(args ...string) ([]byte, error) {
		return []byte(""), nil
	}
	report1, err := NewRuntimeWrangler(pidRoot).Status()
	require.NoError(t, err)
	units1 := make(map[string]HostServiceUnit, len(report1.Units))
	for _, u := range report1.Units {
		units1[u.Name] = u
	}
	assert.True(t, units1["scheduler"].Running)
	assert.Equal(t, "active via pidfile", units1["scheduler"].Details)
	assert.True(t, units1["mcp-daemon"].Running)
	assert.Equal(t, "active via pidfile", units1["mcp-daemon"].Details)

	// 2. Registered root with running scheduler + legacy PW/MCP labels + short list line.
	launchctlRunner = nil
	regRoot := t.TempDir()
	_, instErr := InstallRoot(regRoot)
	require.NoError(t, instErr)

	listOut := strings.Join([]string{
		"4242\t0\t" + LegacyPrivilegedWriterUnitLabel(),
		"4343\t0\t" + LegacyMCPDaemonUnitLabel(),
		"com.zqk.short.entry.only",
	}, "\n")
	launchctlRunner = func(args ...string) ([]byte, error) {
		if len(args) >= 1 && args[0] == "print" {
			return []byte("state = running\npid = 4141\n"), nil
		}
		return []byte(listOut), nil
	}
	systemctlRunner = func(args ...string) ([]byte, error) {
		return []byte("running"), nil
	}

	report2, err2 := NewRuntimeWrangler(regRoot).Status()
	require.NoError(t, err2)
	units2 := make(map[string]HostServiceUnit, len(report2.Units))
	for _, u := range report2.Units {
		units2[u.Name] = u
	}
	assert.True(t, units2["scheduler"].Running)
	assert.True(t, units2["privileged-writer"].Running)
	assert.Contains(t, units2["privileged-writer"].Details, "legacy label")
	assert.True(t, units2["mcp-daemon"].Running)
	assert.Contains(t, units2["mcp-daemon"].Details, "legacy label")

	shortPID, shortRun, shortDet := inspectLaunchAgent("com.zqk.short.entry.only")
	assert.Equal(t, 0, shortPID)
	assert.False(t, shortRun)
	assert.Equal(t, "loaded", shortDet)

	// 3. Wrangler Start fails closed when adapter Start returns an error.
	failRunner := func(args ...string) ([]byte, error) { return nil, errors.New("start failed") }
	launchctlRunner = failRunner
	systemctlRunner = failRunner
	startErr := NewRuntimeWrangler(regRoot).Start()
	require.Error(t, startErr)
	assert.Contains(t, startErr.Error(), "start scheduler host service")
}
