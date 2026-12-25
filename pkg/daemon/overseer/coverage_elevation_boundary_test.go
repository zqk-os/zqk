//go:build !windows

package overseer

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/daemon/singleton"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	covOverseerDaemonName = "cov-boundary-daemon"
	covOverseerBlockData  = "blocking-entry"
	covOverseerFakePID    = 42424
	covOverseerLockSuffix = ".lock"
)

type covStubAddr string

func (a covStubAddr) Network() string { return "unix" }
func (a covStubAddr) String() string  { return string(a) }

type covFaultConn struct {
	payload     []byte
	offset      int
	deadlineErr error
	writeErr    error
}

func (c *covFaultConn) Read(p []byte) (int, error) {
	if c.offset >= len(c.payload) {
		return 0, io.EOF
	}
	n := copy(p, c.payload[c.offset:])
	c.offset += n
	return n, nil
}

func (c *covFaultConn) Write(p []byte) (int, error) {
	if c.writeErr != nil {
		return 0, c.writeErr
	}
	return len(p), nil
}

func (c *covFaultConn) Close() error                     { return nil }
func (c *covFaultConn) LocalAddr() net.Addr              { return covStubAddr("local") }
func (c *covFaultConn) RemoteAddr() net.Addr             { return covStubAddr("remote") }
func (c *covFaultConn) SetDeadline(time.Time) error      { return c.deadlineErr }
func (c *covFaultConn) SetReadDeadline(time.Time) error  { return c.deadlineErr }
func (c *covFaultConn) SetWriteDeadline(time.Time) error { return c.deadlineErr }

type covClosedListener struct{}

func (covClosedListener) Accept() (net.Conn, error) { return nil, net.ErrClosed }
func (covClosedListener) Close() error              { return errors.New("listener close failure") }
func (covClosedListener) Addr() net.Addr            { return covStubAddr("closed") }

func newCovTestSupervisor(t *testing.T) (string, *Registry, *Supervisor) {
	t.Helper()
	root := t.TempDir()
	reg := NewRegistry(DefaultRegistryPath(root))
	pgMgr, err := NewProcessGroupManager(false)
	require.NoError(t, err)
	sup := NewSupervisor(root, reg, pgMgr)
	return root, reg, sup
}

func createCovNonEmptyDir(t *testing.T, dirPath string) {
	t.Helper()
	require.NoError(t, fileutil.MkdirAll(dirPath, paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(filepath.Join(dirPath, "keep"), []byte(covOverseerBlockData), paths.FilePerm600))
}

func writeCovExecutableScript(t *testing.T, dir, name, body string) string {
	t.Helper()
	scriptPath := filepath.Join(dir, name)
	require.NoError(t, fileutil.WriteFile(scriptPath, []byte(body), 0o755))
	return scriptPath
}

func seedCovBlockedProcess(t *testing.T, reg *Registry, sup *Supervisor, exitedCh chan struct{}) {
	t.Helper()
	require.NoError(t, reg.Set(&DaemonSpec{
		Name:         covOverseerDaemonName,
		Command:      []string{"true"},
		DesiredState: DesiredStateDisabled,
	}))
	sup.mu.Lock()
	sup.processes[covOverseerDaemonName] = &managedProcess{name: covOverseerDaemonName, pid: 1, exited: exitedCh}
	sup.mu.Unlock()
}

func TestSupervisor_LifecycleCancelStopAndDetachBoundaries(t *testing.T) {
	t.Parallel()

	root, reg, sup := newCovTestSupervisor(t)
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()

	// Start with canceled context while prior doneCh is still open returns ctx.Err().
	prevDone := make(chan struct{})
	sup.mu.Lock()
	sup.stopCh = make(chan struct{})
	sup.doneCh = prevDone
	sup.mu.Unlock()
	err := sup.Start(canceledCtx, 10*time.Millisecond)
	require.ErrorIs(t, err, context.Canceled)

	// Stop with canceled context while doneCh is still open returns ctx.Err().
	err = sup.Stop(canceledCtx)
	require.ErrorIs(t, err, context.Canceled)

	// Clear doneCh; reconcileLocked returns nil immediately when stopCh is already closed.
	sup.mu.Lock()
	sup.doneCh = nil
	sup.mu.Unlock()
	require.NoError(t, sup.Reconcile(context.Background()))

	// terminateProcessesAndWait falls back to cmd.Process.Pid and logs TerminateGroup errors (PGID 1).
	exitedCh := make(chan struct{})
	close(exitedCh)
	err = sup.terminateProcessesAndWait(context.Background(), []*managedProcess{
		{
			name:   covOverseerDaemonName,
			pid:    0,
			cmd:    &exec.Cmd{Process: &os.Process{Pid: 1}},
			exited: exitedCh,
		},
	}, 20*time.Millisecond)
	require.NoError(t, err)

	// Stop propagates terminateProcessesAndWait cancellation when a tracked process does not exit.
	unclosedCh := make(chan struct{})
	sup.mu.Lock()
	sup.processes[covOverseerDaemonName] = &managedProcess{name: covOverseerDaemonName, pid: 1, exited: unclosedCh}
	sup.statuses[covOverseerDaemonName] = &DaemonStatus{Name: covOverseerDaemonName, ActualState: ActualStateRunning}
	sup.mu.Unlock()
	err = sup.Stop(canceledCtx)
	require.ErrorIs(t, err, context.Canceled)

	// Stop logs non-ENOENT error when status file path is blocked by a non-empty directory.
	createCovNonEmptyDir(t, StatusFilePath(root))
	require.NoError(t, sup.Stop(context.Background()))

	// Restart and RemoveDaemon handle canceled terminateProcessesAndWait deterministically.
	seedCovBlockedProcess(t, reg, sup, unclosedCh)
	err = sup.Restart(canceledCtx, covOverseerDaemonName)
	require.ErrorIs(t, err, context.Canceled)

	seedCovBlockedProcess(t, reg, sup, unclosedCh)
	require.NoError(t, sup.RemoveDaemon(canceledCtx, covOverseerDaemonName))
}

func TestSupervisor_ExitMonitorMissingStatusAndHealthCandidateSkip(t *testing.T) {
	t.Parallel()

	_, _, sup := newCovTestSupervisor(t)

	// collectRunningHealthCandidatesLocked skips nil and already-exited processes.
	closedCh := make(chan struct{})
	close(closedCh)
	sup.mu.Lock()
	sup.processes["nil-proc"] = nil
	sup.processes["exited-proc"] = &managedProcess{name: "exited-proc", pid: 100, exited: closedCh}
	sup.statuses["exited-proc"] = &DaemonStatus{Name: "exited-proc", ActualState: ActualStateRunning}
	cands := sup.collectRunningHealthCandidatesLocked()
	sup.mu.Unlock()
	assert.Empty(t, cands)

	// monitorProcessExit emits shutdown telemetry even if status entry was deleted before exit.
	cmd := testkit.ManagedCommand(t, t.Context(), "true")
	require.NoError(t, cmd.Start())
	proc := &managedProcess{
		name:   covOverseerDaemonName,
		cmd:    cmd,
		pid:    cmd.Process.Pid,
		gen:    7,
		exited: make(chan struct{}),
	}
	cycleStop := make(chan struct{})
	close(cycleStop)
	sup.mu.Lock()
	sup.processes[covOverseerDaemonName] = proc
	delete(sup.statuses, covOverseerDaemonName)
	sup.mu.Unlock()

	var wg sync.WaitGroup
	wg.Add(1)
	goroutinelabels.NewGoroutine("test_overseer_exit_monitor", "verify exit monitor without status map entry").
		WithCleanup(wg.Done).
		StartSimple(func() {
			sup.monitorProcessExit(covOverseerDaemonName, proc, &DaemonSpec{Name: covOverseerDaemonName}, nil, cycleStop)
		})
	wg.Wait()
	<-proc.exited
	sup.mu.Lock()
	_, stillTracked := sup.processes[covOverseerDaemonName]
	sup.mu.Unlock()
	assert.False(t, stillTracked)
}

func TestSupervisor_StartAbortsWhenStopClosedDuringReconcile(t *testing.T) {
	t.Parallel()

	_, reg, sup := newCovTestSupervisor(t)
	for _, spec := range reg.List() {
		require.NoError(t, reg.SetDesiredState(spec.Name, DesiredStateDisabled))
	}
	require.NoError(t, reg.Set(&DaemonSpec{
		Name:         covOverseerDaemonName,
		Command:      []string{"/bin/echo", "ok"},
		DesiredState: DesiredStateEnabled,
	}))
	sup.SetCommandExecutor(func(ctx context.Context, _ string, _ ...string) *exec.Cmd {
		closeChannelOnce(sup.stopCh)
		return testkit.ManagedCommand(t, ctx, "true")
	})

	require.NoError(t, sup.Start(context.Background(), 50*time.Millisecond))
	require.NoError(t, sup.Stop(context.Background()))
}

func TestIPCServer_StartStopServeAndHandlerErrorBoundaries(t *testing.T) {
	t.Parallel()

	_, reg, sup := newCovTestSupervisor(t)
	blockingSockDir := filepath.Join(t.TempDir(), "overseer.sock")
	createCovNonEmptyDir(t, blockingSockDir)

	srv := NewIPCServer(blockingSockDir, sup)
	require.Error(t, srv.Start())

	// Stop logs listener close failure and non-ENOENT socket removal failure cleanly.
	srv.listener = covClosedListener{}
	require.NoError(t, srv.Stop())

	// serve exits cleanly on net.ErrClosed even when stopCh is not closed.
	serveSrv := NewIPCServer(filepath.Join(t.TempDir(), "unused.sock"), sup)
	serveSrv.listener = covClosedListener{}
	serveSrv.serve()

	// handleConnection logs SetDeadline error and json.Encoder write errors for both invalid and valid JSON.
	badJSONConn := &covFaultConn{
		payload:     []byte("{invalid\n"),
		deadlineErr: errors.New("deadline failed"),
		writeErr:    errors.New("write failed"),
	}
	serveSrv.handleConnection(badJSONConn)

	validJSONConn := &covFaultConn{
		payload:  []byte(`{"action":"status"}` + "\n"),
		writeErr: errors.New("encode failed"),
	}
	serveSrv.handleConnection(validJSONConn)

	// singleDaemonSuccessResponse handles missing status gracefully.
	resp := serveSrv.singleDaemonSuccessResponse("does-not-exist")
	assert.True(t, resp.Success)
	assert.Empty(t, resp.Daemons)

	// handleRestartRequest surfaces errors when ctx is canceled for both all-targets and single-target.
	unclosedCh := make(chan struct{})
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()

	seedCovBlockedProcess(t, reg, sup, unclosedCh)
	restartAllResp := serveSrv.handleRestartRequest(canceledCtx, "")
	assert.False(t, restartAllResp.Success)

	seedCovBlockedProcess(t, reg, sup, unclosedCh)
	restartOneResp := serveSrv.handleRestartRequest(canceledCtx, covOverseerDaemonName)
	assert.False(t, restartOneResp.Success)
}

func TestResourceTelemetry_DefaultInspectorFallbackBoundaries(t *testing.T) {
	fakeBin := t.TempDir()
	writeCovExecutableScript(t, fakeBin, "ps", "#!/bin/sh\nif [ \"$1\" = \"-eo\" ]; then exit 1; fi\necho \"not-a-number\"\n")
	writeCovExecutableScript(t, fakeBin, "lsof", "#!/bin/sh\nexit 1\n")
	t.Setenv("PATH", fakeBin)

	inspector := NewDefaultProcessInspector()
	var nilCtx context.Context
	ctx, cancel := inspector.withTimeout(nilCtx)
	cancel()
	assert.NotNil(t, ctx)

	metrics, err := inspector.InspectProcess(context.Background(), os.Getpid())
	require.NoError(t, err)
	assert.Equal(t, ProcessMetrics{}, metrics)

	_, err = inspector.countDescendantProcesses(context.Background(), os.Getpid())
	assert.Error(t, err)

	fds, err := inspector.countOpenFDs(context.Background(), os.Getpid())
	require.NoError(t, err)
	assert.GreaterOrEqual(t, fds, 0)
}

func TestStatusFileAndBinaryState_LockPermissionAndProbeWarningBoundaries(t *testing.T) {
	// Verify SetIPCSendHookForTest(nil) restores the real IPCClient.Send hook.
	restoreIPC := SetIPCSendHookForTest(nil)
	defer restoreIPC()

	root := t.TempDir()
	lockPath := singleton.LockFilePath(root, "overseer")
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(lockPath), paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(lockPath, []byte(fmt.Sprintf("pid: %d\nproject_root: %s\n", covOverseerFakePID, root)), 0o000))
	t.Cleanup(func() {
		if err := fileutil.Chmod(lockPath, paths.FilePerm600); err != nil {
			t.Logf("cleanup chmod lockfile: %v", err)
		}
	})

	probe := ProbeOverseerStatus(context.Background(), root, "")
	assert.Equal(t, OverseerStateUnverifiable, probe.State)
	assert.True(t, probe.InspectionDenied)

	// enrichStoppedOrUnverifiableDaemonStatus logs non-dead probe errors cleanly.
	warnRoot := t.TempDir()
	daemonLock := singleton.LockFilePath(warnRoot, covOverseerDaemonName)
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(daemonLock), paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(daemonLock, []byte(fmt.Sprintf("pid: %d\nproject_root: %s\n", covOverseerFakePID, warnRoot)), paths.FilePerm600))

	restoreProbe := SetProbeProcessHookForTest(func(int) (ProcessProbeState, error) {
		return ProcessStateAlive, errors.New("non-fatal probe warning")
	})
	defer restoreProbe()

	st := &DaemonStatus{Name: covOverseerDaemonName, DesiredState: DesiredStateEnabled, ActualState: ActualStateStopped}
	enrichStoppedOrUnverifiableDaemonStatus(warnRoot, st, false)
	assert.False(t, st.Supervised)
}

func TestRecycleAndHostService_ErrorLoggingAndMeshLabelBoundaries(t *testing.T) {
	t.Parallel()

	// ShouldCleanLegacyPlistForRoot handles valid mesh seat-worker label when targetAbsRoot is empty.
	meshLabel := "com.zqk.mesh.deadbeef12345678.seat-alpha"
	shouldClean := ShouldCleanLegacyPlistForRoot(meshLabel, "/nonexistent/zqk/root", "")
	assert.True(t, shouldClean)

	// stopProjectOverseer & stopStandaloneDaemons log stopPIDFn errors without aborting recycle.
	root := t.TempDir()
	spawnStandaloneLockProcess(t, root, "overseer")

	result := &RecycleResult{ProjectRoot: root}
	stopErrFn := func(context.Context, int, time.Duration) error {
		return errors.New("synthetic stop failure")
	}
	stopProjectOverseer(context.Background(), root, os.Getpid(), 20*time.Millisecond, NewIPCClient(SocketPath(root)), stopErrFn, result)
	assert.Contains(t, result.StoppedDaemons, "overseer")

	stopStandaloneDaemons(context.Background(), root, os.Getpid(), 20*time.Millisecond, stopErrFn, result)
	assert.Contains(t, result.StoppedDaemons, "overseer")
}

func setupFakeLaunchctlEnv(t *testing.T) (launchDir, modeFile, labelFile string) {
	t.Helper()
	fakeBin := t.TempDir()
	modeFile = filepath.Join(fakeBin, "launchctl.mode")
	require.NoError(t, fileutil.WriteFile(modeFile, []byte("ok"), paths.FilePerm600))
	labelFile = filepath.Join(fakeBin, "launchctl.label")
	require.NoError(t, fileutil.WriteFile(labelFile, []byte(""), paths.FilePerm600))

	launchctlScript := fmt.Sprintf(`#!/bin/sh
mode=$(cat %q)
label=$(cat %q)
case "$1" in
  list)
    if [ "$mode" = "list_fail" ]; then exit 1; fi
    if [ "$mode" = "loaded_no_pid" ]; then echo "-	0	$label"; exit 0; fi
    echo "%d	0	$label"
    exit 0
    ;;
  bootstrap)
    if [ "$mode" = "bootstrap_fail" ] || [ "$mode" = "all_load_fail" ]; then exit 1; fi
    exit 0
    ;;
  load)
    if [ "$mode" = "all_load_fail" ]; then exit 1; fi
    exit 0
    ;;
  bootout|unload)
    exit 1
    ;;
esac
exit 0
`, modeFile, labelFile, covOverseerFakePID)
	writeCovExecutableScript(t, fakeBin, "launchctl", launchctlScript)
	t.Setenv("PATH", fakeBin+string(os.PathListSeparator)+os.Getenv("PATH"))

	launchDir = filepath.Join(t.TempDir(), "LaunchAgents")
	t.Setenv("ZQK_LAUNCH_AGENTS_DIR", launchDir)
	return launchDir, modeFile, labelFile
}

func TestHostServiceDarwin_LaunchAgentInstallAndCleanup(t *testing.T) {
	if runtime.GOOS != "darwin" {
		_, err := LaunchAgentsDir()
		assert.Error(t, err)
		_, err = CleanLegacyLaunchAgents()
		assert.NoError(t, err)
		_, err = InstallOverseerLaunchAgent(t.TempDir(), "")
		assert.Error(t, err)
		assert.Error(t, UninstallOverseerLaunchAgentForRoot(t.TempDir()))
		st, err := StatusOverseerLaunchAgent()
		assert.NoError(t, err)
		assert.NotNil(t, st)
		return
	}

	launchDir, modeFile, labelFile := setupFakeLaunchctlEnv(t)

	dir, err := LaunchAgentsDir()
	require.NoError(t, err)
	assert.Equal(t, launchDir, dir)

	cleaned, err := CleanLegacyLaunchAgents()
	require.NoError(t, err)
	assert.Empty(t, cleaned)

	absRoot, err := filepath.Abs(t.TempDir())
	require.NoError(t, err)
	label := OverseerUnitLabel(absRoot)
	require.NoError(t, fileutil.WriteFile(labelFile, []byte(label), paths.FilePerm600))

	require.NoError(t, fileutil.MkdirAll(filepath.Join(launchDir, "disabled"), paths.DirPerm755))
	require.NoError(t, fileutil.MkdirAll(filepath.Join(launchDir, "nested-dir"), paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(filepath.Join(launchDir, "com.apple.ignore.plist"), []byte("<plist/>"), paths.FilePerm600))
	require.NoError(t, fileutil.WriteFile(filepath.Join(launchDir, label+".plist"), []byte("<plist/>"), paths.FilePerm600))

	legacyPlist := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0"><dict><key>WorkingDirectory</key><string>%s</string></dict></plist>`, absRoot)
	require.NoError(t, fileutil.WriteFile(filepath.Join(launchDir, "com.zqk.scheduler.legacy.plist"), []byte(legacyPlist), paths.FilePerm600))
	require.NoError(t, fileutil.WriteFile(filepath.Join(launchDir, "disabled", "com.zqk.mcp.legacy.plist"), []byte(legacyPlist), paths.FilePerm600))

	binPath := filepath.Join(absRoot, "bin", "zqk")
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(binPath), paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(binPath, []byte("#!/bin/sh\n"), 0o755))

	st, err := InstallOverseerLaunchAgent(absRoot, "")
	require.NoError(t, err)
	assert.True(t, st.Installed && st.Loaded && st.Running)
	assert.Equal(t, covOverseerFakePID, st.PID)
	assert.Len(t, st.CleanedUnits, 2)

	require.NoError(t, fileutil.Remove(binPath))
	require.NoError(t, fileutil.WriteFile(modeFile, []byte("bootstrap_fail"), paths.FilePerm600))
	st, err = InstallOverseerLaunchAgent(absRoot, "")
	require.NoError(t, err)
	assert.True(t, st.Installed)
}

func TestHostServiceDarwin_LaunchAgentErrorAndUninstallBoundaries(t *testing.T) {
	if runtime.GOOS != "darwin" {
		return
	}

	_, modeFile, labelFile := setupFakeLaunchctlEnv(t)
	absRoot, err := filepath.Abs(t.TempDir())
	require.NoError(t, err)
	require.NoError(t, fileutil.WriteFile(labelFile, []byte(OverseerUnitLabel(absRoot)), paths.FilePerm600))
	binPath := filepath.Join(absRoot, "bin", "zqk")

	require.NoError(t, fileutil.WriteFile(modeFile, []byte("all_load_fail"), paths.FilePerm600))
	_, err = InstallOverseerLaunchAgent(absRoot, binPath)
	require.Error(t, err)

	require.NoError(t, fileutil.WriteFile(modeFile, []byte("loaded_no_pid"), paths.FilePerm600))
	st, err := StatusOverseerLaunchAgentForRoot(absRoot)
	require.NoError(t, err)
	assert.True(t, st.Loaded)
	assert.False(t, st.Running)

	_, err = StatusOverseerLaunchAgent()
	require.NoError(t, err)

	require.NoError(t, fileutil.WriteFile(modeFile, []byte("list_fail"), paths.FilePerm600))
	_, err = InstallOverseerLaunchAgent(absRoot, binPath)
	require.Error(t, err)
	assert.True(t, strings.Contains(err.Error(), "launchctl list"))

	require.NoError(t, UninstallOverseerLaunchAgentForRoot(absRoot))
	require.NoError(t, UninstallOverseerLaunchAgent())

	_, err = CleanLegacyLaunchAgents()
	require.NoError(t, err)

	blockingFile := filepath.Join(t.TempDir(), "not-a-dir")
	require.NoError(t, fileutil.WriteFile(blockingFile, []byte(covOverseerBlockData), paths.FilePerm600))
	t.Setenv("ZQK_LAUNCH_AGENTS_DIR", filepath.Join(blockingFile, "LaunchAgents"))
	_, err = InstallOverseerLaunchAgent(absRoot, binPath)
	require.Error(t, err)
}
