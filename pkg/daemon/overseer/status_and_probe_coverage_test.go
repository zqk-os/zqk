//go:build !windows

package overseer

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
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

func TestStatusFile_EdgeCasesAndErrorPaths(t *testing.T) {
	// Resetting test hooks with nil restores defaults without panicking.
	restoreProc := SetProbeProcessHookForTest(nil)
	defer restoreProc()
	restoreIPC := SetIPCSendHookForTest(nil)
	defer restoreIPC()

	// IsFresh negative and default-maxAge branches.
	var nilSnap *OverseerStatusSnapshot
	assert.False(t, nilSnap.IsFresh(time.Now(), DefaultStatusFileMaxAge))
	zeroSnap := &OverseerStatusSnapshot{OverseerPID: 100}
	assert.False(t, zeroSnap.IsFresh(time.Now(), 0))
	freshSnap := &OverseerStatusSnapshot{OverseerPID: 100, UpdatedAt: time.Now()}
	assert.True(t, freshSnap.IsFresh(time.Now(), 0))

	// Empty projectRoot guards.
	assert.NoError(t, WriteOverseerStatusFile("   ", *freshSnap))
	assert.NoError(t, RemoveOverseerStatusFile("   "))
	_, err := ReadOverseerStatusFile("   ")
	assert.ErrorIs(t, err, os.ErrNotExist)

	// Write failure when .zqk is a regular file.
	blockedRoot := t.TempDir()
	require.NoError(t, fileutil.WriteFile(filepath.Join(blockedRoot, paths.ProjectDataDir), []byte("file"), paths.FilePerm644))
	assert.Error(t, WriteOverseerStatusFile(blockedRoot, *freshSnap))

	// Corrupt JSON read failure.
	corruptRoot := t.TempDir()
	statusPath := StatusFilePath(corruptRoot)
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(statusPath)))
	require.NoError(t, fileutil.WriteFile(statusPath, []byte("{corrupt"), paths.FilePerm644))
	_, err = ReadOverseerStatusFile(corruptRoot)
	assert.Error(t, err)

	// Remove failure when status file path is a non-empty directory.
	dirRoot := t.TempDir()
	dirStatusPath := StatusFilePath(dirRoot)
	require.NoError(t, fileutil.EnsureDir(dirStatusPath))
	require.NoError(t, fileutil.WriteFile(filepath.Join(dirStatusPath, "child"), []byte("x"), paths.FilePerm644))
	assert.Error(t, RemoveOverseerStatusFile(dirRoot))
}

func TestProbeOverseerStatus_IPCAndLockfileBranches(t *testing.T) {
	// 1. Default IPC hook path (nil ctx falls back to Background).
	emptyRoot := t.TempDir()
	var nilCtx context.Context
	res := ProbeOverseerStatus(nilCtx, emptyRoot, "")
	assert.Equal(t, OverseerStateStopped, res.State)

	// 2. IPC success and IPC error responses.
	t.Run("ipc_success_and_error", func(t *testing.T) {
		restore := SetIPCSendHookForTest(func(context.Context, *IPCClient, IPCRequest) (*IPCResponse, error) {
			return &IPCResponse{Success: true, Daemons: []DaemonStatus{{Name: "scheduler"}}}, nil
		})
		defer restore()

		okRes := ProbeOverseerStatus(context.Background(), emptyRoot, "")
		assert.Equal(t, OverseerStateRunning, okRes.State)
		assert.Equal(t, "ipc", okRes.Source)
		require.Len(t, okRes.Daemons, 1)

		restoreErr := SetIPCSendHookForTest(func(context.Context, *IPCClient, IPCRequest) (*IPCResponse, error) {
			return &IPCResponse{Success: false, Error: "unknown daemon"}, nil
		})
		defer restoreErr()

		errRes := ProbeOverseerStatus(context.Background(), emptyRoot, "missing")
		assert.Equal(t, OverseerStateRunning, errRes.State)
		assert.Equal(t, "ipc", errRes.Source)
		assert.Equal(t, "unknown daemon", errRes.IPCError)
	})

	// 3. Fresh heartbeat where IPC returns ECONNREFUSED but ProbeProcess returns EPERM.
	t.Run("heartbeat_proc_unverifiable_reason", func(t *testing.T) {
		root := t.TempDir()
		require.NoError(t, WriteOverseerStatusFile(root, OverseerStatusSnapshot{
			OverseerPID: 61234,
			ProjectRoot: root,
			UpdatedAt:   time.Now().UTC(),
		}))
		restoreIPC := SetIPCSendHookForTest(func(context.Context, *IPCClient, IPCRequest) (*IPCResponse, error) {
			return nil, syscall.ECONNREFUSED
		})
		defer restoreIPC()
		restoreProc := SetProbeProcessHookForTest(func(int) (ProcessProbeState, error) {
			return ProcessStateUnverifiable, syscall.EPERM
		})
		defer restoreProc()

		hbRes := ProbeOverseerStatus(context.Background(), root, "")
		assert.Equal(t, OverseerStateRunning, hbRes.State)
		assert.Equal(t, "heartbeat_file", hbRes.Source)
		assert.True(t, hbRes.InspectionDenied)
		assert.Contains(t, hbRes.InspectionReason, "operation not permitted")
	})

	// 4. Lockfile alive + IPC denied, and IPC denied with no lockfile.
	t.Run("lockfile_alive_and_ipc_denied", func(t *testing.T) {
		root := t.TempDir()
		release, err := singleton.Guard(root, "overseer")
		require.NoError(t, err)
		defer release()

		restoreIPC := SetIPCSendHookForTest(func(context.Context, *IPCClient, IPCRequest) (*IPCResponse, error) {
			return nil, fmt.Errorf("dial socket: %w", syscall.EPERM)
		})
		defer restoreIPC()
		restoreProc := SetProbeProcessHookForTest(func(int) (ProcessProbeState, error) {
			return ProcessStateAlive, nil
		})
		defer restoreProc()

		lockedRes := ProbeOverseerStatus(context.Background(), root, "")
		assert.Equal(t, OverseerStateUnverifiable, lockedRes.State)
		assert.Equal(t, "lockfile", lockedRes.Source)
		assert.Equal(t, os.Getpid(), lockedRes.OverseerPID)
		assert.True(t, lockedRes.InspectionDenied)

		noLockRes := ProbeOverseerStatus(context.Background(), t.TempDir(), "")
		assert.Equal(t, OverseerStateUnverifiable, noLockRes.State)
		assert.Equal(t, "none", noLockRes.Source)
		assert.True(t, noLockRes.InspectionDenied)
	})
}

func TestProbeProcessOS_ZeroDeadAndInitPID(t *testing.T) {
	state, err := probeProcessOS(0)
	assert.Equal(t, ProcessStateDead, state)
	assert.NoError(t, err)

	state, err = probeProcessOS(-5)
	assert.Equal(t, ProcessStateDead, state)
	assert.NoError(t, err)

	state, err = probeProcessOS(os.Getpid())
	assert.Equal(t, ProcessStateAlive, state)
	assert.NoError(t, err)

	cmd := testkit.ManagedCommand(t, context.Background(), "/bin/sh", "-c", "exit 0")
	require.NoError(t, cmd.Start())
	deadPID := cmd.Process.Pid
	require.NoError(t, cmd.Wait())

	state, err = probeProcessOS(deadPID)
	assert.Equal(t, ProcessStateDead, state)
	assert.Error(t, err)

	if os.Geteuid() != 0 {
		state, err = probeProcessOS(1)
		assert.Equal(t, ProcessStateUnverifiable, state)
		assert.Error(t, err)
	}
}

func TestBinaryState_EnrichEdgeCasesAndEmptyFingerprint(t *testing.T) {
	fp := FingerprintExecutable("   ", "v1.2.3")
	assert.Empty(t, fp.Path)
	assert.Equal(t, "v1.2.3", fp.Version)

	// Nil status is a safe no-op.
	EnrichDaemonStatusWithOptions(t.TempDir(), nil, fp, false)

	// Unverifiable PID in lockfile sets ActualStateUnknown with PID hint.
	root := t.TempDir()
	lockPath := singleton.LockFilePath(root, "ambient")
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(lockPath)))
	require.NoError(t, fileutil.WriteFile(
		lockPath,
		[]byte(fmt.Sprintf("pid: 54321\ndaemon: ambient\nproject_root: %s\n", root)),
		paths.FilePerm644,
	))
	restoreProc := SetProbeProcessHookForTest(func(pid int) (ProcessProbeState, error) {
		if pid == 54321 {
			return ProcessStateUnverifiable, syscall.EPERM
		}
		return ProcessStateDead, syscall.ESRCH
	})
	defer restoreProc()

	st := DaemonStatus{Name: "ambient", DesiredState: DesiredStateEnabled, ActualState: ActualStateStopped}
	EnrichDaemonStatusWithOptions(root, &st, fp, false)
	assert.Equal(t, ActualStateUnknown, st.ActualState)
	assert.Equal(t, 54321, st.PID)
	assert.Contains(t, st.Hint, "pid 54321 recorded in the lock file")

	// No lockfile + overseerUnverifiable sets ActualStateUnknown with unreachable hint.
	stUnreach := DaemonStatus{Name: "steward", DesiredState: DesiredStateEnabled, ActualState: ActualStateStopped}
	EnrichDaemonStatusWithOptions(t.TempDir(), &stUnreach, fp, true)
	assert.Equal(t, ActualStateUnknown, stUnreach.ActualState)
	assert.Contains(t, stUnreach.Hint, "overseer unreachable")
}

func TestProcessGroupManager_TerminateEdgeCasesAndLeader(t *testing.T) {
	leaderMgr, err := NewProcessGroupManager(true)
	require.NoError(t, err)
	assert.True(t, leaderMgr.IsLeader())
	assert.Greater(t, leaderMgr.PGID(), 0)

	// Invalid PGID (<= 1) refused when targetPgid <= 0 falls back to manager PGID.
	badMgr := &ProcessGroupManager{pgid: 1, children: make(map[int]*exec.Cmd)}
	assert.Error(t, badMgr.TerminateGroup(context.Background(), 0, 10*time.Millisecond))

	// Child ignoring SIGTERM: force-killed on grace timeout and on context cancel.
	spawnStubborn := func(t *testing.T) (*exec.Cmd, chan error) {
		t.Helper()
		cmd := testkit.ManagedCommand(t, context.Background(), "/bin/sh", "-c", `trap '' TERM; printf 'ready\n'; read line`)
		_, pipeErr := cmd.StdinPipe()
		require.NoError(t, pipeErr)
		stdout, outErr := cmd.StdoutPipe()
		require.NoError(t, outErr)
		leaderMgr.PrepareCommand(cmd, true)
		require.NoError(t, cmd.Start())
		readyLine, readErr := bufio.NewReader(stdout).ReadString('\n')
		require.NoError(t, readErr)
		require.Equal(t, "ready\n", readyLine)
		done := make(chan error, 1)
		goroutinelabels.NewGoroutine("test_pg_stubborn_wait", "reap stubborn process group child").
			StartSimple(func() { done <- cmd.Wait() })
		return cmd, done
	}

	cmdGrace, doneGrace := spawnStubborn(t)
	require.NoError(t, leaderMgr.TerminateGroup(context.Background(), cmdGrace.Process.Pid, 30*time.Millisecond))
	select {
	case <-doneGrace:
	case <-time.After(2 * time.Second):
		t.Fatal("stubborn group did not terminate after grace timeout")
	}

	cmdCancel, doneCancel := spawnStubborn(t)
	shortCtx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	err = leaderMgr.TerminateGroup(shortCtx, cmdCancel.Process.Pid, 5*time.Second)
	assert.ErrorIs(t, err, context.DeadlineExceeded)
	select {
	case <-doneCancel:
	case <-time.After(2 * time.Second):
		t.Fatal("stubborn group did not terminate on context cancel")
	}
}
