//go:build !windows

package overseer

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/brand"
	"github.com/zqk-os/zqk/pkg/daemon/singleton"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/observability"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

type failingObservabilityRecorder struct{}

func (failingObservabilityRecorder) IsEnabled() bool { return true }
func (failingObservabilityRecorder) Record(string, observability.Builder) error {
	return errors.New("synthetic recorder write error")
}

func TestSupervisorHealth_DefensiveGuardsAndFailingRecorder(t *testing.T) {
	t.Cleanup(observability.ResetDefaultFactoryForTest)
	observability.ResetDefaultFactoryForTest()

	var nilSup *Supervisor
	nilSup.RegisterHealthProbe("x", func(context.Context) error { return nil })

	root := t.TempDir()
	reg := NewRegistry(DefaultRegistryPath(root))
	pgMgr, err := NewProcessGroupManager(false)
	require.NoError(t, err)
	sup := NewSupervisor(root, reg, pgMgr)
	sup.RegisterHealthProbe("", func(context.Context) error { return nil })

	// collectRunningHealthCandidatesLocked skips non-running and falls back to cmd.Process.Pid.
	sup.mu.Lock()
	sup.processes["stopped-p"] = &managedProcess{name: "stopped-p", pid: 111, exited: make(chan struct{})}
	sup.statuses["stopped-p"] = &DaemonStatus{Name: "stopped-p", ActualState: ActualStateStopped}
	sup.processes["cmd-pid-p"] = &managedProcess{
		name:   "cmd-pid-p",
		pid:    0,
		cmd:    &exec.Cmd{Process: &os.Process{Pid: 4321}},
		gen:    1,
		exited: make(chan struct{}),
	}
	sup.statuses["cmd-pid-p"] = &DaemonStatus{Name: "cmd-pid-p", ActualState: ActualStateRunning}
	cands := sup.collectRunningHealthCandidatesLocked()
	sup.mu.Unlock()
	require.Len(t, cands, 1)
	assert.Equal(t, 4321, cands[0].pid)

	// evaluateRunningHealth handles nil ctx, closed exited, dead PID, probe error, and cancelled ctx.
	closedCh := make(chan struct{})
	close(closedCh)
	var nilCtx context.Context
	sup.evaluateRunningHealth(nilCtx, []runningHealthCandidate{{name: "exited", pid: 10, exited: closedCh}})

	cancelledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	sup.evaluateRunningHealth(cancelledCtx, []runningHealthCandidate{{name: "c", pid: 10, exited: make(chan struct{})}})

	restoreDead := SetProbeProcessHookForTest(func(int) (ProcessProbeState, error) {
		return ProcessStateDead, nil
	})
	sup.evaluateRunningHealth(context.Background(), []runningHealthCandidate{{name: "dead", pid: 222, exited: make(chan struct{})}})
	restoreDead()

	restoreErr := SetProbeProcessHookForTest(func(int) (ProcessProbeState, error) {
		return ProcessStateAlive, errors.New("non-fatal probe warning")
	})
	defer restoreErr()
	observability.DefaultFactory().RegisterRecorder(overseerComponentName, failingObservabilityRecorder{})
	sup.evaluateRunningHealth(context.Background(), []runningHealthCandidate{{name: "cmd-pid-p", pid: 4321, gen: 1, exited: make(chan struct{})}})
}

func TestSupervisor_DefensiveLifecycleAndBackoffHelpers(t *testing.T) {
	// Nil/empty helper guards.
	var nilProc *managedProcess
	nilProc.signalExited()
	(&managedProcess{}).signalExited()
	assert.False(t, isGoTestProcess(999999999))
	assert.False(t, isChannelClosed(nil))
	closeChannelOnce(nil)

	// computeRestartBackoff clamp branches.
	spec := &DaemonSpec{BackoffMin: 100 * time.Millisecond, BackoffMax: 500 * time.Millisecond}
	assert.Equal(t, 100*time.Millisecond, computeRestartBackoff(spec, 0))
	assert.Equal(t, 500*time.Millisecond, computeRestartBackoff(spec, 10))
	invertedSpec := &DaemonSpec{BackoffMin: 200 * time.Millisecond, BackoffMax: 50 * time.Millisecond}
	assert.Equal(t, 200*time.Millisecond, computeRestartBackoff(invertedSpec, 1))

	// applyProcessExitStatusLocked with DesiredStateDisabled.
	st := &DaemonStatus{Name: "d", DesiredState: DesiredStateDisabled, ActualState: ActualStateRunning}
	applyProcessExitStatusLocked(st, spec, nil, errors.New("exit 1"), false)
	assert.Equal(t, ActualStateStopped, st.ActualState)

	// monitorProcessExit with nil proc and nil cmd.
	root := t.TempDir()
	reg := NewRegistry(DefaultRegistryPath(root))
	pgMgr, err := NewProcessGroupManager(false)
	require.NoError(t, err)
	sup := NewSupervisor(root, reg, pgMgr)
	sup.monitorProcessExit("nil-proc", nil, spec, nil, make(chan struct{}))
	exitedCh := make(chan struct{})
	sup.monitorProcessExit("nil-cmd", &managedProcess{exited: exitedCh}, spec, nil, make(chan struct{}))
	assert.True(t, isChannelClosed(exitedCh))

	// resolveDaemonRoleBinary fallback branches for command[0].
	assert.NotEmpty(t, resolveDaemonRoleBinary(root, &DaemonSpec{Name: "custom-a", Command: []string{"ambient"}}, "/fallback/bin"))
	assert.NotEmpty(t, resolveDaemonRoleBinary(root, &DaemonSpec{Name: "custom-b", Command: []string{"broker"}}, "/fallback/bin"))

	// buildDaemonCmdLocked handles nil lifetimeCtx.
	sup.mu.Lock()
	sup.lifetimeCtx = nil
	cmd, buf := sup.buildDaemonCmdLocked("/bin/echo", []string{"hi"}, &DaemonSpec{Name: "echo"})
	sup.mu.Unlock()
	require.NotNil(t, cmd)
	require.NotNil(t, buf)

	// writeStatusSnapshot empty projectRoot, non-positive interval, and write failure.
	emptySup := NewSupervisor("", reg, pgMgr)
	emptySup.writeStatusSnapshot(true)

	blockedRoot := t.TempDir()
	require.NoError(t, fileutil.WriteFile(filepath.Join(blockedRoot, paths.ProjectDataDir), []byte("file"), paths.FilePerm644))
	blockedSup := NewSupervisor(blockedRoot, reg, pgMgr)
	blockedSup.statusWriteInterval = 0
	blockedSup.writeStatusSnapshot(true)
}

func TestSupervisor_ReconcileCommandsAndErrorBranches(t *testing.T) {
	root := t.TempDir()
	reg := NewRegistry(DefaultRegistryPath(root))
	pgMgr, err := NewProcessGroupManager(false)
	require.NoError(t, err)
	sup := NewSupervisor(root, reg, pgMgr)

	// Start(nil, 0) and Stop(nil) default context and pollInterval cleanly.
	var nilCtx context.Context
	require.NoError(t, sup.Start(nilCtx, 0))
	require.NoError(t, sup.Stop(nilCtx))

	// Start with cancelled context fails initial reconcile cleanly.
	cancelledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	assert.ErrorIs(t, sup.Start(cancelledCtx, 50*time.Millisecond), context.Canceled)

	// Fresh supervisor for reconcile, command resolution, and launch error branches.
	sup2 := NewSupervisor(root, reg, pgMgr)
	require.NoError(t, sup2.Reconcile(nilCtx))

	// Disabling a daemon in ActualStateBackoff clears backoff and health state.
	require.NoError(t, reg.Set(&DaemonSpec{
		Name:         "backoff-daemon",
		Command:      []string{"/nonexistent/bin"},
		DesiredState: DesiredStateDisabled,
	}))
	sup2.mu.Lock()
	sup2.statuses["backoff-daemon"] = &DaemonStatus{
		Name:               "backoff-daemon",
		DesiredState:       DesiredStateDisabled,
		ActualState:        ActualStateBackoff,
		BackoffUntil:       time.Now().Add(time.Minute),
		HealthState:        HealthStateDegraded,
		HealthFailureCount: 2,
	}
	sup2.mu.Unlock()
	require.NoError(t, sup2.Reconcile(context.Background()))
	st, err := sup2.GetStatus("backoff-daemon")
	require.NoError(t, err)
	assert.Equal(t, ActualStateStopped, st.ActualState)
	assert.True(t, st.BackoffUntil.IsZero())
	assert.Zero(t, st.HealthFailureCount)

	// resolveDaemonCommandLocked: empty command, product executable, and local bin/ candidate.
	sup2.SetCommandExecutor(func(ctx context.Context, name string, args ...string) *exec.Cmd {
		return testkit.ManagedCommand(t, ctx, name, args...)
	})
	sup2.mu.Lock()
	_, _, err = sup2.resolveDaemonCommandLocked(&DaemonSpec{Name: "empty"})
	assert.Error(t, err)
	exe, _, err := sup2.resolveDaemonCommandLocked(&DaemonSpec{Name: "prod", Command: []string{brand.ExecutableName(), "daemon"}})
	assert.NoError(t, err)
	assert.NotEmpty(t, exe)
	localBin := filepath.Join(root, "bin", "custom-local-tool")
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(localBin)))
	require.NoError(t, fileutil.WriteFile(localBin, []byte("#!/bin/sh\nexit 0\n"), paths.DirPerm755))
	resolvedLocal, _, err := sup2.resolveDaemonCommandLocked(&DaemonSpec{Name: "local", Command: []string{"custom-local-tool"}})
	sup2.mu.Unlock()
	require.NoError(t, err)
	assert.Equal(t, localBin, resolvedLocal)

	// launchDaemonLocked failure sets ActualStateCrashed.
	require.NoError(t, reg.Set(&DaemonSpec{
		Name:         "bad-exec",
		Command:      []string{filepath.Join(root, "no-such-binary")},
		DesiredState: DesiredStateEnabled,
	}))
	require.NoError(t, sup2.Reconcile(context.Background()))
	badSt, err := sup2.GetStatus("bad-exec")
	require.NoError(t, err)
	assert.Equal(t, ActualStateCrashed, badSt.ActualState)

	// terminateProcessesAndWait skips nil/zero-pid and handles cancelled ctx.
	unclosed := make(chan struct{})
	err = sup2.terminateProcessesAndWait(cancelledCtx, []*managedProcess{nil, {pid: 0}, {name: "stuck", pid: 0, exited: unclosed}}, 10*time.Millisecond)
	assert.ErrorIs(t, err, context.Canceled)

	// Enable/Disable/AddDaemon/RemoveDaemon/Restart error and nil-ctx guards.
	assert.Error(t, sup2.Enable(context.Background(), "missing-daemon"))
	assert.Error(t, sup2.Disable(context.Background(), "missing-daemon"))
	assert.Error(t, sup2.AddDaemon(context.Background(), nil))
	assert.Error(t, sup2.RemoveDaemon(nilCtx, "missing-daemon"))
	require.NoError(t, sup2.restartTargets(nilCtx, []string{"backoff-daemon"}))
}

func TestSupervisor_AdoptStandaloneGuardBranches(t *testing.T) {
	root := t.TempDir()
	reg := NewRegistry(DefaultRegistryPath(root))
	pgMgr, err := NewProcessGroupManager(false)
	require.NoError(t, err)
	sup := NewSupervisor(root, reg, pgMgr)

	// Nil spec / empty name guard.
	adopted, err := sup.adoptStandaloneDaemon(context.Background(), nil, nil)
	assert.False(t, adopted)
	assert.NoError(t, err)

	// Lock held by current process is refused as unsafe PID.
	releaseSelf, err := singleton.Guard(root, "self-daemon")
	require.NoError(t, err)
	defer releaseSelf()
	adopted, err = sup.adoptStandaloneDaemon(context.Background(), &DaemonSpec{Name: "self-daemon"}, nil)
	assert.False(t, adopted)
	assert.Error(t, err)

	// Spawn standalone child holding lock for remaining guard checks.
	_, childPID, _ := spawnStandaloneLockProcess(t, root, "child-daemon")

	// Already tracked PID returns false, nil.
	adopted, err = sup.adoptStandaloneDaemon(context.Background(), &DaemonSpec{Name: "child-daemon"}, map[int]struct{}{childPID: {}})
	assert.False(t, adopted)
	assert.NoError(t, err)

	// Stopper error is wrapped and returned.
	sup.SetStandaloneStopper(func(context.Context, int, time.Duration) error {
		return errors.New("stopper refused")
	})
	sup.SetAdoptGracePeriod(25 * time.Millisecond)
	adopted, err = sup.adoptStandaloneDaemon(context.Background(), &DaemonSpec{Name: "child-daemon"}, nil)
	assert.False(t, adopted)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "stop standalone daemon")

	// No-op stopper causes lock-release wait timeout.
	sup.SetStandaloneStopper(func(context.Context, int, time.Duration) error { return nil })
	adopted, err = sup.adoptStandaloneDaemon(context.Background(), &DaemonSpec{Name: "child-daemon"}, nil)
	assert.False(t, adopted)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "timed out waiting for standalone daemon")

	// Foreign project_root in lock metadata skips adoption safely.
	lockPath := singleton.LockFilePath(root, "child-daemon")
	require.NoError(t, fileutil.WriteFile(lockPath, []byte(fmt.Sprintf("pid: %d\ndaemon: child-daemon\nproject_root: %s\n", childPID, t.TempDir())), paths.FilePerm644))
	adopted, err = sup.adoptStandaloneDaemon(context.Background(), &DaemonSpec{Name: "child-daemon"}, nil)
	assert.False(t, adopted)
	assert.NoError(t, err)

	// Missing project_root in lock metadata falls back to cmdline verification and fails closed.
	require.NoError(t, fileutil.WriteFile(lockPath, []byte(fmt.Sprintf("pid: %d\ndaemon: child-daemon\n", childPID)), paths.FilePerm644))
	adopted, err = sup.adoptStandaloneDaemon(context.Background(), &DaemonSpec{Name: "child-daemon"}, nil)
	assert.False(t, adopted)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unable to verify project root ownership")

	// Unparseable lock metadata yields unsafe PID 0 and fails closed.
	require.NoError(t, fileutil.WriteFile(lockPath, []byte("not-a-valid-lock"), paths.FilePerm644))
	adopted, err = sup.adoptStandaloneDaemon(context.Background(), &DaemonSpec{Name: "child-daemon"}, nil)
	assert.False(t, adopted)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unsafe PID 0")
}

func TestIPCServerAndClient_ErrorBranchesAndDefaultShutdown(t *testing.T) {
	// Start fails when socket parent dir is a regular file.
	blocked := t.TempDir()
	blocker := filepath.Join(blocked, "not-a-dir")
	require.NoError(t, fileutil.WriteFile(blocker, []byte("x"), paths.FilePerm644))
	badSrv := NewIPCServer(filepath.Join(blocker, "overseer.sock"), nil)
	assert.Error(t, badSrv.Start())

	// Spin up real IPC server backed by a supervisor whose registry path is unwritable
	// for testing start/stop/add/remove error responses.
	root := t.TempDir()
	regDir := filepath.Join(root, "reg-is-dir")
	require.NoError(t, fileutil.EnsureDir(regDir))
	reg := NewRegistry(regDir)
	reg.Daemons["worker"] = &DaemonSpec{Name: "worker", Command: []string{"worker"}, DesiredState: DesiredStateDisabled}

	pgMgr, err := NewProcessGroupManager(false)
	require.NoError(t, err)
	sup := NewSupervisor(root, reg, pgMgr)

	sockPath := SocketPath(root)
	srv := NewIPCServer(sockPath, sup)
	require.NoError(t, srv.Start())
	t.Cleanup(func() {
		if stopErr := srv.Stop(); stopErr != nil {
			t.Errorf("ipc stop: %v", stopErr)
		}
	})

	// Empty connection closes cleanly without crashing server.
	emptyConn, err := net.Dial("unix", sockPath)
	require.NoError(t, err)
	require.NoError(t, emptyConn.Close())

	// Malformed JSON returns invalid request envelope error.
	badConn, err := net.Dial("unix", sockPath)
	require.NoError(t, err)
	_, err = badConn.Write([]byte("{bad-json\n"))
	require.NoError(t, err)
	line, err := bufio.NewReader(badConn).ReadBytes('\n')
	require.NoError(t, err)
	require.NoError(t, badConn.Close())
	var badResp IPCResponse
	require.NoError(t, json.Unmarshal(line, &badResp))
	assert.False(t, badResp.Success)
	assert.Contains(t, badResp.Error, "invalid request envelope")

	// Registry save failure surfaces via start/stop/add/remove IPC responses.
	client := NewIPCClient(sockPath)
	for _, req := range []IPCRequest{
		{Action: "start", Target: "worker"},
		{Action: "stop", Target: "worker"},
		{Action: "add", Spec: &DaemonSpec{Name: "new-d"}},
		{Action: "remove", Target: "missing-d"},
	} {
		resp, sendErr := client.Send(context.Background(), req)
		require.NoError(t, sendErr)
		assert.False(t, resp.Success, "expected failure for %+v", req)
		assert.NotEmpty(t, resp.Error)
	}

	// Default shutdown handler (onShutdown == nil) stops supervisor cleanly.
	shutdownResp, err := client.Send(context.Background(), IPCRequest{Action: "shutdown"})
	require.NoError(t, err)
	assert.True(t, shutdownResp.Success)
	require.Eventually(t, func() bool {
		return isChannelClosed(sup.stopCh)
	}, 2*time.Second, 15*time.Millisecond, "default shutdown handler did not stop supervisor")

	// IPCClient.Send returns decode error if peer closes without writing response.
	eofSock := SocketPath(t.TempDir())
	require.NoError(t, paths.EnsureUnixSocketDir(eofSock))
	ln, err := net.Listen("unix", eofSock)
	require.NoError(t, err)
	peerDone := acceptAndCloseAfterRequestLine(t, ln)
	defer func() {
		if closeErr := ln.Close(); closeErr != nil {
			t.Logf("close eof listener: %v", closeErr)
		}
		<-peerDone
		if rmErr := fileutil.Remove(eofSock); rmErr != nil && !fileutil.IsNotExist(rmErr) {
			t.Logf("remove eof sock: %v", rmErr)
		}
	}()
	_, err = NewIPCClient(eofSock).Send(context.Background(), IPCRequest{Action: "status"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "decode response")
}

func acceptAndCloseAfterRequestLine(t *testing.T, ln net.Listener) <-chan struct{} {
	t.Helper()
	done := make(chan struct{})
	goroutinelabels.NewGoroutine("test_ipc_eof_peer", "read request line and close unix connection").
		StartSimple(func() {
			defer close(done)
			conn, accErr := ln.Accept()
			if accErr != nil {
				return
			}
			if dlErr := conn.SetReadDeadline(time.Now().Add(2 * time.Second)); dlErr != nil {
				t.Logf("set read deadline on accepted conn: %v", dlErr)
			}
			if _, readErr := bufio.NewReader(conn).ReadBytes('\n'); readErr != nil {
				t.Logf("read request line on accepted conn: %v", readErr)
			}
			if closeErr := conn.Close(); closeErr != nil {
				t.Logf("close accepted conn: %v", closeErr)
			}
		})
	return done
}

func TestRegistryAndHostService_ErrorAndEdgeBranches(t *testing.T) {
	assert.Equal(t, ActualState("running (supervision unverifiable)"), FormatSupervisionUnverifiableState(0))
	assert.Empty(t, projectRootFromRegistryPath(filepath.Join(string(filepath.Separator), "nonexistent-zqk-dir", "registry.json")))

	// Registry.Load error when path is a directory.
	dirReg := NewRegistry(t.TempDir())
	assert.Error(t, dirReg.Load())

	// Registry.Load error on invalid JSON.
	corruptPath := filepath.Join(t.TempDir(), "registry.json")
	require.NoError(t, fileutil.WriteFile(corruptPath, []byte("{bad"), paths.FilePerm644))
	assert.Error(t, NewRegistry(corruptPath).Load())

	// Registry.Load with null daemons map seeds defaults cleanly.
	nullPath := filepath.Join(t.TempDir(), "registry.json")
	require.NoError(t, fileutil.WriteFile(nullPath, []byte(`{"daemons": null}`), paths.FilePerm644))
	nullReg := NewRegistry(nullPath)
	require.NoError(t, nullReg.Load())
	assert.NotEmpty(t, nullReg.List())

	// Registry.Set / SetDesiredState validation and save error when parent is a file.
	blocker := filepath.Join(t.TempDir(), "file-parent")
	require.NoError(t, fileutil.WriteFile(blocker, []byte("x"), paths.FilePerm644))
	unwritableReg := NewRegistry(filepath.Join(blocker, "registry.json"))
	assert.Error(t, unwritableReg.Set(nil))
	assert.Error(t, unwritableReg.Set(&DaemonSpec{Name: "w"}))
	assert.Error(t, unwritableReg.SetDesiredState("missing", DesiredStateEnabled))

	// dropBareAccountAPIKeysFromDaemonSpecs clears sole env map to nil.
	apiKey := zqkenv.APIKey().Name()
	specs := map[string]*DaemonSpec{
		"writer": {Name: "writer", Env: map[string]string{apiKey: "ACC-12345"}},
	}
	assert.True(t, dropBareAccountAPIKeysFromDaemonSpecs(specs))
	assert.Nil(t, specs["writer"].Env)

	// OverseerServiceSpec with empty binaryPath and empty PATH env.
	t.Setenv("PATH", "")
	svcSpec := OverseerServiceSpec(t.TempDir(), "")
	assert.NotEmpty(t, svcSpec.Environment["PATH"])
	assert.NotEmpty(t, svcSpec.Executable)

	// ShouldCleanLegacyPlistForRoot mesh branches.
	assert.IsType(t, false, ShouldCleanLegacyPlistForRoot("com.zqk.mesh.seat.abc123.worker1", "", ""))
	assert.IsType(t, false, ShouldCleanLegacyPlistForRoot("com.zqk.mesh.legacy-custom", "", ""))

	// Resource telemetry parser & nil-context edge cases.
	var nilCtx context.Context
	snap, err := CollectResourceSnapshot(nilCtx, nil, nil)
	require.NoError(t, err)
	assert.NotNil(t, snap)
	_, _, ok := parsePSRSSAndCPU("onlyonefield")
	assert.False(t, ok)
	rss, cpu, ok := parsePSRSSAndCPU("18446744073709551615 NaN")
	assert.True(t, ok)
	assert.Equal(t, uint64(^uint64(0)), rss)
	assert.Zero(t, cpu)
	assert.Equal(t, 2, countDescendantsFromPSTable("10 1\n20 10\n10 20\n", 1))
}
