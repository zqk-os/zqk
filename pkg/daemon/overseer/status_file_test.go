package overseer

import (
	"context"
	"errors"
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
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestOverseerStatusFile_WriteReadFreshnessAndRemove(t *testing.T) {
	projectRoot := t.TempDir()
	now := time.Now().UTC().Truncate(time.Second)

	snap := OverseerStatusSnapshot{
		OverseerPID:  42424,
		OverseerPGID: 42424,
		ProjectRoot:  projectRoot,
		UpdatedAt:    now,
		Binary:       BinaryFingerprint{Version: "v0.12.0", Path: "/usr/local/bin/zqk"},
		Daemons: []DaemonStatus{
			{
				Name:          "scheduler",
				DesiredState:  DesiredStateEnabled,
				ActualState:   ActualStateRunning,
				PID:           42425,
				Supervised:    true,
				BinaryVersion: "v0.12.0",
			},
		},
	}

	require.NoError(t, WriteOverseerStatusFile(projectRoot, snap))
	assert.FileExists(t, StatusFilePath(projectRoot))

	got, err := ReadOverseerStatusFile(projectRoot)
	require.NoError(t, err)
	assert.Equal(t, 42424, got.OverseerPID)
	assert.Equal(t, "v0.12.0", got.Binary.Version)
	require.Len(t, got.Daemons, 1)
	assert.Equal(t, "scheduler", got.Daemons[0].Name)
	assert.True(t, got.IsFresh(now.Add(5*time.Second), DefaultStatusFileMaxAge))
	assert.False(t, got.IsFresh(now.Add(DefaultStatusFileMaxAge+time.Second), DefaultStatusFileMaxAge))

	require.NoError(t, RemoveOverseerStatusFile(projectRoot))
	_, err = ReadOverseerStatusFile(projectRoot)
	assert.True(t, os.IsNotExist(err))
}

func TestSupervisor_WritesAndRemovesHeartbeatFile(t *testing.T) {
	projectRoot := t.TempDir()
	reg := NewRegistry(DefaultRegistryPath(projectRoot))
	require.NoError(t, reg.Set(&DaemonSpec{
		Name:          "worker",
		Command:       []string{"sleep", "5"},
		DesiredState:  DesiredStateEnabled,
		RestartPolicy: RestartPolicyNever,
	}))

	pgMgr, err := NewProcessGroupManager(false)
	require.NoError(t, err)

	sup := NewSupervisor(projectRoot, reg, pgMgr)
	sup.SetCommandExecutor(func(ctx context.Context, name string, args ...string) *exec.Cmd {
		return testkit.ManagedCommand(t, ctx, "sleep", "5")
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	require.NoError(t, sup.Start(ctx, 50*time.Millisecond))

	snap, err := ReadOverseerStatusFile(projectRoot)
	require.NoError(t, err)
	assert.Equal(t, os.Getpid(), snap.OverseerPID)
	assert.True(t, snap.IsFresh(time.Now(), DefaultStatusFileMaxAge))
	require.Len(t, snap.Daemons, 1)
	assert.Equal(t, "worker", snap.Daemons[0].Name)
	assert.Equal(t, ActualStateRunning, snap.Daemons[0].ActualState)
	assert.True(t, snap.Daemons[0].Supervised)

	stopCtx, stopCancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer stopCancel()
	require.NoError(t, sup.Stop(stopCtx))

	_, err = ReadOverseerStatusFile(projectRoot)
	assert.True(t, os.IsNotExist(err), "status file should be removed on clean supervisor stop")
}

func TestProbeOverseerStatus_SandboxEPERMWithLockfileReportsUnverifiable(t *testing.T) {
	projectRoot := t.TempDir()
	lockPath := singleton.LockFilePath(projectRoot, "overseer")
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(lockPath)))
	require.NoError(t, fileutil.WriteFile(
		lockPath,
		[]byte(fmt.Sprintf("pid: 55123\ndaemon: overseer\nproject_root: %s\nstarted_at: %s\n", projectRoot, time.Now().UTC().Format(time.RFC3339))),
		paths.FilePerm644,
	))

	restoreIPC := SetIPCSendHookForTest(func(context.Context, *IPCClient, IPCRequest) (*IPCResponse, error) {
		return nil, fmt.Errorf("dial overseer socket: %w", syscall.EPERM)
	})
	defer restoreIPC()

	restoreProc := SetProbeProcessHookForTest(func(pid int) (ProcessProbeState, error) {
		assert.Equal(t, 55123, pid)
		return ProcessStateUnverifiable, syscall.EPERM
	})
	defer restoreProc()

	res := ProbeOverseerStatus(context.Background(), projectRoot, "")
	assert.Equal(t, OverseerStateUnverifiable, res.State)
	assert.True(t, res.InspectionDenied)
	assert.Equal(t, 55123, res.OverseerPID)
	assert.Contains(t, res.InspectionReason, "pid 55123 recorded in the lock file; liveness not checkable here")
}

func TestProbeOverseerStatus_FreshHeartbeatConfirmsRunningUnderSandboxEPERM(t *testing.T) {
	projectRoot := t.TempDir()
	currentBin := CurrentBinaryFingerprint()

	require.NoError(t, WriteOverseerStatusFile(projectRoot, OverseerStatusSnapshot{
		OverseerPID: 60001,
		ProjectRoot: projectRoot,
		UpdatedAt:   time.Now().UTC(),
		Binary:      currentBin,
		Daemons: []DaemonStatus{
			{
				Name:          "scheduler",
				DesiredState:  DesiredStateEnabled,
				ActualState:   ActualStateRunning,
				PID:           60002,
				Supervised:    true,
				BinaryPath:    currentBin.Path,
				BinaryVersion: currentBin.Version,
				BinaryMtime:   currentBin.Mtime,
				BinarySHA256:  currentBin.SHA256,
			},
			{
				Name:          "ambient",
				DesiredState:  DesiredStateEnabled,
				ActualState:   ActualStateRunning,
				PID:           60003,
				Supervised:    true,
				BinaryPath:    currentBin.Path,
				BinaryVersion: currentBin.Version,
				BinaryMtime:   currentBin.Mtime,
				BinarySHA256:  currentBin.SHA256,
			},
		},
	}))

	restoreIPC := SetIPCSendHookForTest(func(context.Context, *IPCClient, IPCRequest) (*IPCResponse, error) {
		return nil, fmt.Errorf("dial overseer socket: %w", syscall.EPERM)
	})
	defer restoreIPC()

	restoreProc := SetProbeProcessHookForTest(func(pid int) (ProcessProbeState, error) {
		return ProcessStateUnverifiable, syscall.EPERM
	})
	defer restoreProc()

	res := ProbeOverseerStatus(context.Background(), projectRoot, "")
	assert.Equal(t, OverseerStateRunning, res.State)
	assert.Equal(t, "heartbeat_file", res.Source)
	assert.Equal(t, 60001, res.OverseerPID)
	assert.True(t, res.InspectionDenied)
	require.Len(t, res.Daemons, 2)
	assert.Equal(t, "ambient", res.Daemons[0].Name)
	assert.Equal(t, "scheduler", res.Daemons[1].Name)

	// Target filtering also works against heartbeat snapshot
	targetRes := ProbeOverseerStatus(context.Background(), projectRoot, "scheduler")
	assert.Equal(t, OverseerStateRunning, targetRes.State)
	require.Len(t, targetRes.Daemons, 1)
	assert.Equal(t, "scheduler", targetRes.Daemons[0].Name)
}

func TestProbeOverseerStatus_GenuineDeadOverseerReportsStopped(t *testing.T) {
	projectRoot := t.TempDir()

	// Write stale heartbeat file (> DefaultStatusFileMaxAge) and dead lockfile PID
	require.NoError(t, WriteOverseerStatusFile(projectRoot, OverseerStatusSnapshot{
		OverseerPID: 70001,
		ProjectRoot: projectRoot,
		UpdatedAt:   time.Now().UTC().Add(-2 * time.Minute),
	}))
	lockPath := singleton.LockFilePath(projectRoot, "overseer")
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(lockPath)))
	require.NoError(t, fileutil.WriteFile(
		lockPath,
		[]byte(fmt.Sprintf("pid: 70001\ndaemon: overseer\nproject_root: %s\nstarted_at: %s\n", projectRoot, time.Now().UTC().Add(-5*time.Minute).Format(time.RFC3339))),
		paths.FilePerm644,
	))

	restoreIPC := SetIPCSendHookForTest(func(context.Context, *IPCClient, IPCRequest) (*IPCResponse, error) {
		return nil, os.ErrNotExist
	})
	defer restoreIPC()

	restoreProc := SetProbeProcessHookForTest(func(pid int) (ProcessProbeState, error) {
		return ProcessStateDead, syscall.ESRCH
	})
	defer restoreProc()

	res := ProbeOverseerStatus(context.Background(), projectRoot, "")
	assert.Equal(t, OverseerStateStopped, res.State)
	assert.False(t, res.InspectionDenied)
}

func TestProbeOverseerStatus_FreshHeartbeatIgnoredWhenPIDConfirmedESRCH(t *testing.T) {
	projectRoot := t.TempDir()

	require.NoError(t, WriteOverseerStatusFile(projectRoot, OverseerStatusSnapshot{
		OverseerPID: 70002,
		ProjectRoot: projectRoot,
		UpdatedAt:   time.Now().UTC(),
		Daemons:     []DaemonStatus{{Name: "scheduler", DesiredState: DesiredStateEnabled, ActualState: ActualStateRunning, Supervised: true}},
	}))

	restoreIPC := SetIPCSendHookForTest(func(context.Context, *IPCClient, IPCRequest) (*IPCResponse, error) {
		return nil, syscall.ECONNREFUSED
	})
	defer restoreIPC()

	restoreProc := SetProbeProcessHookForTest(func(pid int) (ProcessProbeState, error) {
		return ProcessStateDead, syscall.ESRCH
	})
	defer restoreProc()

	res := ProbeOverseerStatus(context.Background(), projectRoot, "")
	assert.Equal(t, OverseerStateStopped, res.State)
	assert.False(t, res.InspectionDenied)
}

func TestEnrichDaemonStatusWithOptions_UnverifiableDoesNotClaimUnsupervised(t *testing.T) {
	projectRoot := t.TempDir()
	release, err := singleton.Guard(projectRoot, "scheduler")
	require.NoError(t, err)
	defer release()

	st := DaemonStatus{
		Name:         "scheduler",
		DesiredState: DesiredStateEnabled,
		ActualState:  ActualStateUnknown,
	}
	EnrichDaemonStatusWithOptions(projectRoot, &st, CurrentBinaryFingerprint(), true)

	assert.Equal(t, FormatSupervisionUnverifiableState(os.Getpid()), st.ActualState)
	assert.NotContains(t, string(st.ActualState), "unsupervised")
	assert.NotContains(t, st.Hint, "recycle")
	assert.NotContains(t, st.Hint, "unsupervised")
}

func TestIsInspectionDeniedError(t *testing.T) {
	assert.False(t, IsInspectionDeniedError(nil))
	assert.True(t, IsInspectionDeniedError(syscall.EPERM))
	assert.True(t, IsInspectionDeniedError(syscall.EACCES))
	assert.True(t, IsInspectionDeniedError(os.ErrPermission))
	assert.True(t, IsInspectionDeniedError(errors.New("ps: operation not permitted")))
	assert.True(t, IsInspectionDeniedError(errors.New("pgrep: Cannot get process list")))
	assert.True(t, IsInspectionDeniedError(errors.New("sysmon request failed with error: sysmond service not found")))
	assert.False(t, IsInspectionDeniedError(syscall.ENOENT))
	assert.False(t, IsInspectionDeniedError(syscall.ECONNREFUSED))
}
