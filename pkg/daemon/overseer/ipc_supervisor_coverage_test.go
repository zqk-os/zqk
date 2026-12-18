package overseer

import (
	"context"
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/testkit"
)

func newTestSupervisorWithDisabledDefaults(t *testing.T) (*Supervisor, *Registry, string) {
	t.Helper()
	tempDir := t.TempDir()
	reg := NewRegistry(filepath.Join(tempDir, "registry.json"))
	require.NoError(t, reg.Load())
	for _, spec := range reg.List() {
		require.NoError(t, reg.SetDesiredState(spec.Name, DesiredStateDisabled))
	}
	pgMgr, err := NewProcessGroupManager(false)
	require.NoError(t, err)
	sup := NewSupervisor(tempDir, reg, pgMgr)
	sup.SetAdoptGracePeriod(50 * time.Millisecond)
	sup.SetCommandExecutor(func(ctx context.Context, _ string, _ ...string) *exec.Cmd {
		return testkit.ManagedCommand(t, ctx, "/bin/sh", "-c", "sleep 30")
	})
	t.Cleanup(func() {
		stopCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = sup.Stop(stopCtx)
	})
	return sup, reg, tempDir
}

func TestBoundedTailBuffer_TruncationAndSummary(t *testing.T) {
	var nilBuf *boundedTailBuffer
	assert.Equal(t, "", nilBuf.TailSummary(64))

	// Default max when <= 0
	defBuf := newBoundedTailBuffer(0)
	assert.Equal(t, defaultStderrTailBytes, defBuf.max)
	assert.Equal(t, "", defBuf.TailSummary(0))

	// Overflow via multiple writes and CRLF normalization
	buf := newBoundedTailBuffer(24)
	n, err := buf.Write([]byte("first line\r\nsecond line\r\n"))
	require.NoError(t, err)
	assert.Equal(t, 25, n)
	assert.Equal(t, "second line", buf.TailSummary(64))

	// Write smaller than max causing ring overflow
	buf2 := newBoundedTailBuffer(16)
	_, err = buf2.Write([]byte("1234567890"))
	require.NoError(t, err)
	_, err = buf2.Write([]byte("abcdefghij"))
	require.NoError(t, err)
	assert.Equal(t, "567890abcdefghij", buf2.TailSummary(64))

	// Truncation of long line with ellipsis
	assert.Equal(t, "567890a...", buf2.TailSummary(10))

	// Blank lines only
	blankBuf := newBoundedTailBuffer(32)
	_, err = blankBuf.Write([]byte("\n  \r\n\t\n"))
	require.NoError(t, err)
	assert.Equal(t, "", blankBuf.TailSummary(32))
}

func TestRegistry_SaveAndFormatUnsupervisedState(t *testing.T) {
	tempDir := t.TempDir()
	regPath := filepath.Join(tempDir, "registry.json")
	reg := NewRegistry(regPath)
	require.NoError(t, reg.Load())
	require.NoError(t, reg.Save())

	assert.Equal(t, ActualState("running (unsupervised, pid=4242)"), FormatUnsupervisedState(4242))
	assert.Equal(t, ActualState("running (unsupervised)"), FormatUnsupervisedState(0))
}

func TestIPCServer_ExecuteRequest_AllActions(t *testing.T) {
	sup, _, tempDir := newTestSupervisorWithDisabledDefaults(t)
	srv := NewIPCServer(filepath.Join(tempDir, "overseer.sock"), sup)

	// Unknown action
	resp := srv.executeRequest(IPCRequest{Action: "bogus"})
	assert.False(t, resp.Success)
	assert.Contains(t, resp.Error, "unknown action")

	// Status all & targeted & unknown
	resp = srv.executeRequest(IPCRequest{Action: "status"})
	assert.True(t, resp.Success)
	assert.NotEmpty(t, resp.Daemons)

	resp = srv.executeRequest(IPCRequest{Action: "status", Target: "nonexistent"})
	assert.False(t, resp.Success)
	assert.NotEmpty(t, resp.Error)

	// Add missing spec
	resp = srv.executeRequest(IPCRequest{Action: "add"})
	assert.False(t, resp.Success)
	assert.Contains(t, resp.Error, "missing daemon specification")

	// Add valid disabled daemon
	resp = srv.executeRequest(IPCRequest{
		Action: "add",
		Spec: &DaemonSpec{
			Name:         "test-worker",
			Command:      []string{"test-worker"},
			DesiredState: DesiredStateDisabled,
		},
	})
	assert.True(t, resp.Success)
	require.Len(t, resp.Daemons, 1)
	assert.Equal(t, "test-worker", resp.Daemons[0].Name)

	// Targeted status for added daemon
	resp = srv.executeRequest(IPCRequest{Action: "status", Target: "test-worker"})
	assert.True(t, resp.Success)
	require.Len(t, resp.Daemons, 1)

	// Start/Enable validation & success
	resp = srv.executeRequest(IPCRequest{Action: "enable"})
	assert.False(t, resp.Success)
	assert.Contains(t, resp.Error, "missing target")

	resp = srv.executeRequest(IPCRequest{Action: "start", Target: "ghost"})
	assert.False(t, resp.Success)
	assert.Contains(t, resp.Error, "unknown daemon")

	resp = srv.executeRequest(IPCRequest{Action: "enable", Target: "test-worker"})
	assert.True(t, resp.Success)
	require.Len(t, resp.Daemons, 1)
	assert.Equal(t, DesiredStateEnabled, resp.Daemons[0].DesiredState)

	// Restart unknown, targeted, and all
	resp = srv.executeRequest(IPCRequest{Action: "restart", Target: "ghost"})
	assert.False(t, resp.Success)
	assert.Contains(t, resp.Error, "unknown daemon")

	resp = srv.executeRequest(IPCRequest{Action: "restart", Target: "test-worker"})
	assert.True(t, resp.Success)
	require.Len(t, resp.Daemons, 1)

	resp = srv.executeRequest(IPCRequest{Action: "restart"})
	assert.True(t, resp.Success)
	assert.NotEmpty(t, resp.Daemons)

	// Stop/Disable validation & success
	resp = srv.executeRequest(IPCRequest{Action: "stop"})
	assert.False(t, resp.Success)
	assert.Contains(t, resp.Error, "missing target")

	resp = srv.executeRequest(IPCRequest{Action: "disable", Target: "ghost"})
	assert.False(t, resp.Success)
	assert.Contains(t, resp.Error, "unknown daemon")

	resp = srv.executeRequest(IPCRequest{Action: "disable", Target: "test-worker"})
	assert.True(t, resp.Success)
	require.Len(t, resp.Daemons, 1)
	assert.Equal(t, DesiredStateDisabled, resp.Daemons[0].DesiredState)

	// Remove missing target & success
	resp = srv.executeRequest(IPCRequest{Action: "remove"})
	assert.False(t, resp.Success)
	assert.Contains(t, resp.Error, "missing target")

	resp = srv.executeRequest(IPCRequest{Action: "remove", Target: "test-worker"})
	assert.True(t, resp.Success)

	// Shutdown with custom handler
	var shutdownCalled atomic.Bool
	srv.SetShutdownHandler(func() {
		shutdownCalled.Store(true)
	})
	resp = srv.executeRequest(IPCRequest{Action: "shutdown"})
	assert.True(t, resp.Success)
	require.Eventually(t, shutdownCalled.Load, 2*time.Second, 10*time.Millisecond)
}

func TestSupervisor_StartStopRestartCycling_ReallocatesChannels(t *testing.T) {
	sup, reg, _ := newTestSupervisorWithDisabledDefaults(t)
	require.NoError(t, reg.Set(&DaemonSpec{
		Name:          "cycle-worker",
		Command:       []string{"cycle-worker"},
		DesiredState:  DesiredStateEnabled,
		RestartPolicy: RestartPolicyAlways,
		BackoffMin:    50 * time.Millisecond,
		BackoffMax:    500 * time.Millisecond,
	}))

	for cycle := range 3 {
		ctx, cancel := context.WithCancel(context.Background())
		require.NoError(t, sup.Start(ctx, 25*time.Millisecond), "cycle %d Start", cycle)

		require.Eventually(t, func() bool {
			st, err := sup.GetStatus("cycle-worker")
			return err == nil && st.ActualState == ActualStateRunning && st.PID > 0
		}, 2*time.Second, 20*time.Millisecond, "cycle %d running", cycle)

		require.NoError(t, sup.Restart(ctx, "cycle-worker"), "cycle %d Restart", cycle)
		stAfterRestart, err := sup.GetStatus("cycle-worker")
		require.NoError(t, err)
		assert.Equal(t, ActualStateRunning, stAfterRestart.ActualState)
		assert.Greater(t, stAfterRestart.PID, 0)

		stopCtx, stopCancel := context.WithTimeout(context.Background(), 3*time.Second)
		require.NoError(t, sup.Stop(stopCtx), "cycle %d Stop", cycle)
		stopCancel()
		cancel()

		// Second Stop in a row must be a safe idempotent no-op.
		require.NoError(t, sup.Stop(context.Background()), "cycle %d idempotent Stop", cycle)
	}

	// Calling Start twice without Stop must cleanly replace the prior loop without double-closing doneCh.
	ctx1, cancel1 := context.WithCancel(context.Background())
	defer cancel1()
	require.NoError(t, sup.Start(ctx1, 25*time.Millisecond))
	ctx2, cancel2 := context.WithCancel(context.Background())
	defer cancel2()
	require.NoError(t, sup.Start(ctx2, 25*time.Millisecond))
	require.NoError(t, sup.RestartAll(ctx2))
	require.NoError(t, sup.Stop(context.Background()))
}

func TestSupervisor_StaleMonitorProcessExitDoesNotClobberRestartedDaemon(t *testing.T) {
	sup, reg, _ := newTestSupervisorWithDisabledDefaults(t)
	spec := &DaemonSpec{
		Name:          "fenced-worker",
		Command:       []string{"fenced-worker"},
		DesiredState:  DesiredStateEnabled,
		RestartPolicy: RestartPolicyAlways,
		BackoffMin:    200 * time.Millisecond,
		BackoffMax:    2 * time.Second,
	}
	require.NoError(t, reg.Set(spec))

	// Use a child that traps TERM briefly so Restart must wait for actual exit.
	sup.SetCommandExecutor(func(ctx context.Context, _ string, _ ...string) *exec.Cmd {
		return testkit.ManagedCommand(t, ctx, "/bin/sh", "-c", `trap 'sleep 0.05; exit 0' TERM; while true; do sleep 0.05; done`)
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	require.NoError(t, sup.Start(ctx, 25*time.Millisecond))

	require.Eventually(t, func() bool {
		st, err := sup.GetStatus("fenced-worker")
		return err == nil && st.ActualState == ActualStateRunning && st.PID > 0
	}, 2*time.Second, 20*time.Millisecond)

	sup.mu.Lock()
	firstProc := sup.processes["fenced-worker"]
	cycleStopCh := sup.stopCh
	sup.mu.Unlock()
	require.NotNil(t, firstProc)
	firstPID := firstProc.cmd.Process.Pid

	require.NoError(t, sup.Restart(ctx, "fenced-worker"))

	// Old process must already be terminated and reaped before Restart returns.
	assert.Equal(t, syscall.ESRCH, syscall.Kill(firstPID, 0), "old process must be terminated before Restart relaunch")

	sup.mu.Lock()
	secondProc := sup.processes["fenced-worker"]
	sup.mu.Unlock()
	require.NotNil(t, secondProc)
	require.NotSame(t, firstProc, secondProc)
	secondPID := secondProc.cmd.Process.Pid
	require.NotEqual(t, firstPID, secondPID)

	// Simulate a delayed stale monitorProcessExit callback for an older generation/cmd exiting non-zero.
	staleCmd := testkit.ManagedCommand(t, ctx, "/bin/sh", "-c", "exit 1")
	require.NoError(t, staleCmd.Start())
	staleProc := &managedProcess{
		cmd:    staleCmd,
		gen:    firstProc.gen,
		exited: make(chan struct{}),
	}
	sup.monitorProcessExit("fenced-worker", staleProc, spec, nil, cycleStopCh)

	// Current restarted daemon state and process entry must remain completely intact.
	st, err := sup.GetStatus("fenced-worker")
	require.NoError(t, err)
	assert.Equal(t, ActualStateRunning, st.ActualState)
	assert.Equal(t, secondPID, st.PID)
	assert.Equal(t, 0, st.RestartCount)

	sup.mu.Lock()
	trackedProc := sup.processes["fenced-worker"]
	sup.mu.Unlock()
	assert.Same(t, secondProc, trackedProc)
}
