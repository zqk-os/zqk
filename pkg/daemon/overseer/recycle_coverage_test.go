//go:build !windows

package overseer

import (
	"bufio"
	"context"
	"os"
	"os/exec"
	"path/filepath"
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

func spawnStandaloneLockProcess(t *testing.T, projectRoot, daemonName string) (*exec.Cmd, int, chan error) {
	t.Helper()
	cmd := testkit.ManagedCommand(t, t.Context(), os.Args[0])
	cmd.Env = append(os.Environ(),
		"TEST_OVERSEER_HELPER=1",
		"TEST_OVERSEER_HELPER_MODE=standalone_daemon",
		"ZQK_PROJECT_ROOT="+projectRoot,
		"TEST_OVERSEER_DAEMON_NAME="+daemonName,
	)
	require.NoError(t, cmd.Start())

	waitDone := make(chan error, 1)
	goroutinelabels.NewGoroutine("test_recycle_standalone_wait", "reap standalone helper process").
		StartSimple(func() {
			waitDone <- cmd.Wait()
		})
	t.Cleanup(func() {
		if cmd.Process != nil {
			if err := cmd.Process.Kill(); err != nil && err != os.ErrProcessDone {
				t.Logf("cleanup kill pid %d: %v", cmd.Process.Pid, err)
			}
		}
		select {
		case <-waitDone:
		case <-time.After(2 * time.Second):
		}
	})

	pid := cmd.Process.Pid
	require.Eventually(t, func() bool {
		running, lockPID, err := singleton.IsDaemonRunning(projectRoot, daemonName)
		return err == nil && running && lockPID == pid
	}, 3*time.Second, 20*time.Millisecond, "standalone %s did not acquire lock", daemonName)
	return cmd, pid, waitDone
}

func writeFakeExitZeroBinary(t *testing.T, dir string) string {
	t.Helper()
	binPath := filepath.Join(dir, "fake-zqk.sh")
	require.NoError(t, fileutil.WriteFile(binPath, []byte("#!/bin/sh\nexit 0\n"), paths.DirPerm755))
	return binPath
}

func TestRecycleProjectDaemons_StopsOverseerLockAndStandaloneDaemons(t *testing.T) {
	root := t.TempDir()
	fakeBin := writeFakeExitZeroBinary(t, root)

	// Hold an overseer lock and a standalone scheduler lock in child processes,
	// plus a self-owned lock that recycle must skip safely.
	_, ovPID, _ := spawnStandaloneLockProcess(t, root, "overseer")
	_, schedPID, _ := spawnStandaloneLockProcess(t, root, "scheduler")
	releaseSelf, err := singleton.Guard(root, "self-held")
	require.NoError(t, err)
	defer releaseSelf()

	var stoppedPIDs []int
	res, err := RecycleProjectDaemons(context.Background(), RecycleOptions{
		ProjectRoot: root,
		BinaryPath:  fakeBin,
		StopOnly:    true,
		GracePeriod: 1 * time.Second,
		StopPID: func(ctx context.Context, pid int, grace time.Duration) error {
			stoppedPIDs = append(stoppedPIDs, pid)
			return terminateSinglePID(ctx, pid, grace)
		},
	})
	require.NoError(t, err)
	assert.Contains(t, stoppedPIDs, ovPID)
	assert.Contains(t, stoppedPIDs, schedPID)
	assert.NotContains(t, stoppedPIDs, os.Getpid())
	assert.Contains(t, res.StoppedDaemons, "overseer")
	assert.Contains(t, res.StoppedDaemons, "scheduler")
	assert.NotContains(t, res.StoppedDaemons, "self-held")
}

func TestRecycleProjectDaemons_IPCShutdownAndDetachedStarterStatusPoll(t *testing.T) {
	root := t.TempDir()
	fakeBin := writeFakeExitZeroBinary(t, root)

	reg := NewRegistry(DefaultRegistryPath(root))
	require.NoError(t, reg.Set(&DaemonSpec{
		Name:          "worker",
		Command:       []string{"worker"},
		DesiredState:  DesiredStateDisabled,
		RestartPolicy: RestartPolicyNever,
	}))
	pgMgr, err := NewProcessGroupManager(false)
	require.NoError(t, err)
	sup := NewSupervisor(root, reg, pgMgr)

	sockPath := SocketPath(root)
	srv := NewIPCServer(sockPath, sup)
	shutdownSeen := make(chan struct{}, 1)
	// Keep server alive after shutdown IPC so the !customStarter status poll loop
	// immediately observes a live IPC socket and enriches returned daemon statuses.
	srv.SetShutdownHandler(func() {
		select {
		case shutdownSeen <- struct{}{}:
		default:
		}
	})
	require.NoError(t, srv.Start())
	t.Cleanup(func() {
		if stopErr := srv.Stop(); stopErr != nil {
			t.Errorf("ipc server stop: %v", stopErr)
		}
	})

	// Hold an overseer lock that does NOT release on shutdown so the fallback
	// stopPIDFn path (lines 102-105) is also exercised deterministically.
	_, ovPID, _ := spawnStandaloneLockProcess(t, root, "overseer")
	var fallbackStopped []int

	res, err := RecycleProjectDaemons(context.Background(), RecycleOptions{
		ProjectRoot:  root,
		BinaryPath:   fakeBin,
		GracePeriod:  100 * time.Millisecond,
		StartTimeout: 500 * time.Millisecond,
		StopPID: func(ctx context.Context, pid int, grace time.Duration) error {
			fallbackStopped = append(fallbackStopped, pid)
			return terminateSinglePID(ctx, pid, time.Second)
		},
	})
	require.NoError(t, err)
	assert.True(t, res.OverseerStarted)
	assert.Greater(t, res.OverseerPID, 0)
	assert.Contains(t, res.StoppedDaemons, "overseer")
	assert.Contains(t, fallbackStopped, ovPID)
	require.Len(t, res.Daemons, 1)
	assert.Equal(t, "worker", res.Daemons[0].Name)

	select {
	case <-shutdownSeen:
	case <-time.After(2 * time.Second):
		t.Fatal("expected IPC shutdown handler to be invoked")
	}
}

func TestRecycleProjectDaemons_DetachedStarterContextCancelledDuringPoll(t *testing.T) {
	root := t.TempDir()
	fakeBin := writeFakeExitZeroBinary(t, root)

	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()

	res, err := RecycleProjectDaemons(ctx, RecycleOptions{
		ProjectRoot:  root,
		BinaryPath:   fakeBin,
		StartTimeout: 2 * time.Second,
	})
	require.NoError(t, err)
	assert.True(t, res.OverseerStarted)
	assert.Greater(t, res.OverseerPID, 0)
	assert.Empty(t, res.Daemons)
}

func TestStartDetachedOverseer_FallbackLogAndMissingBinaryError(t *testing.T) {
	root := t.TempDir()
	fakeBin := writeFakeExitZeroBinary(t, root)

	// Block .zqk with a regular file so openOverseerLogFile fails and falls back to /dev/null.
	require.NoError(t, fileutil.WriteFile(filepath.Join(root, paths.ProjectDataDir), []byte("file"), paths.FilePerm644))
	pid, err := startDetachedOverseer(context.Background(), root, fakeBin)
	require.NoError(t, err)
	assert.Greater(t, pid, 0)

	// Missing executable fails os.StartProcess cleanly.
	_, err = startDetachedOverseer(context.Background(), t.TempDir(), filepath.Join(root, "does-not-exist"))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "spawn detached overseer")
}

func TestWaitForDaemonLockRelease_TimeoutAndContextCancel(t *testing.T) {
	root := t.TempDir()
	release, err := singleton.Guard(root, "stuck-daemon")
	require.NoError(t, err)
	defer release()

	// Deadline expires while lock remains held.
	assert.False(t, waitForDaemonLockRelease(context.Background(), root, "stuck-daemon", 15*time.Millisecond))

	// Context cancelled while lock remains held.
	cancelledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	assert.False(t, waitForDaemonLockRelease(cancelledCtx, root, "stuck-daemon", 2*time.Second))
}

func TestTerminateSinglePID_ValidationESRCHGraceAndContextCancel(t *testing.T) {
	ctx := context.Background()

	// Invalid / self PIDs are refused.
	assert.Error(t, terminateSinglePID(ctx, 0, 50*time.Millisecond))
	assert.Error(t, terminateSinglePID(ctx, 1, 50*time.Millisecond))
	assert.Error(t, terminateSinglePID(ctx, os.Getpid(), 50*time.Millisecond))

	// Already-exited PID returns nil via ESRCH.
	deadCmd := testkit.ManagedCommand(t, ctx, "/bin/sh", "-c", "exit 0")
	require.NoError(t, deadCmd.Start())
	deadPID := deadCmd.Process.Pid
	require.NoError(t, deadCmd.Wait())
	assert.NoError(t, terminateSinglePID(ctx, deadPID, 50*time.Millisecond))

	spawnTrapTerm := func(t *testing.T) (*exec.Cmd, chan error) {
		t.Helper()
		cmd := testkit.ManagedCommand(t, ctx, "/bin/sh", "-c", `trap '' TERM; printf 'ready\n'; read line`)
		_, pipeErr := cmd.StdinPipe()
		require.NoError(t, pipeErr)
		stdout, outErr := cmd.StdoutPipe()
		require.NoError(t, outErr)
		require.NoError(t, cmd.Start())
		readyLine, readErr := bufio.NewReader(stdout).ReadString('\n')
		require.NoError(t, readErr)
		require.Equal(t, "ready\n", readyLine)
		waitCh := make(chan error, 1)
		goroutinelabels.NewGoroutine("test_term_trap_wait", "reap child ignoring SIGTERM").
			StartSimple(func() { waitCh <- cmd.Wait() })
		return cmd, waitCh
	}

	// Process ignoring SIGTERM gets force-killed when grace expires.
	cmdGrace, waitGrace := spawnTrapTerm(t)
	assert.NoError(t, terminateSinglePID(ctx, cmdGrace.Process.Pid, 30*time.Millisecond))
	select {
	case <-waitGrace:
	case <-time.After(2 * time.Second):
		t.Fatal("child ignoring SIGTERM was not killed after grace period")
	}

	// Process ignoring SIGTERM gets force-killed when context expires first.
	cmdCancel, waitCancel := spawnTrapTerm(t)
	shortCtx, cancel := context.WithTimeout(ctx, 30*time.Millisecond)
	defer cancel()
	err := terminateSinglePID(shortCtx, cmdCancel.Process.Pid, 5*time.Second)
	assert.ErrorIs(t, err, context.DeadlineExceeded)
	select {
	case <-waitCancel:
	case <-time.After(2 * time.Second):
		t.Fatal("child ignoring SIGTERM was not killed on context cancel")
	}
}
