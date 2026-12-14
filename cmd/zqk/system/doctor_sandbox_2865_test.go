package system

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/daemon/overseer"
	"github.com/zqk-os/zqk/pkg/daemon/singleton"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestSystemDoctorDaemons_SandboxEPERMWithLockfile_ReportsUnknownWithoutRecycle(t *testing.T) {
	root := setupInitializedDoctorProject(t)

	overseerLockPath := singleton.LockFilePath(root, "overseer")
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(overseerLockPath)))
	require.NoError(t, fileutil.WriteFile(
		overseerLockPath,
		[]byte(fmt.Sprintf("pid: 91000\ndaemon: overseer\nproject_root: %s\nstarted_at: %s\n", root, time.Now().UTC().Format(time.RFC3339))),
		paths.FilePerm644,
	))

	restoreIPC := overseer.SetIPCSendHookForTest(func(context.Context, *overseer.IPCClient, overseer.IPCRequest) (*overseer.IPCResponse, error) {
		return nil, fmt.Errorf("dial overseer socket: %w", syscall.EPERM)
	})
	defer restoreIPC()

	restoreProc := overseer.SetProbeProcessHookForTest(func(pid int) (overseer.ProcessProbeState, error) {
		return overseer.ProcessStateUnverifiable, syscall.EPERM
	})
	defer restoreProc()

	chk := checkDoctorDaemons(context.Background(), root)
	assert.Equal(t, DoctorStatusUnknown, chk.Status)
	assert.Contains(t, chk.Detail, "unknown: cannot inspect overseer from this environment")
	assert.Contains(t, chk.Detail, "pid 91000 recorded in the lock file; liveness not checkable here")
	assert.NotContains(t, strings.ToLower(chk.Detail), "not running")
	assert.NotContains(t, strings.ToLower(chk.Detail), "unsupervised")
	assert.NotContains(t, strings.ToLower(chk.Detail), "recycle")
	assert.Empty(t, chk.Remediation, "must not recommend recycle when inspection is denied")

	// Verify doctor --fix does NOT invoke daemon remediation when status is unknown
	remediateCalled := false
	deps := allPassDoctorDeps()
	deps.checkDaemons = func(ctx context.Context, projectRoot string) DoctorCheck {
		return chk
	}
	deps.remediateDaemons = func(ctx context.Context, projectRoot string) (string, error) {
		remediateCalled = true
		return "recycled", nil
	}

	report := evaluateDoctorReport(context.Background(), root, deps, nil)
	assert.Equal(t, DoctorStatusPass, report.OverallStatus)
	assert.Equal(t, 1, report.Unknown)
	assert.Equal(t, 0, report.Warned)
	assert.Equal(t, 0, report.Failed)

	applied, errs := applyDoctorRemediations(context.Background(), root, report, deps)
	assert.False(t, remediateCalled, "unknown daemon check must never trigger automatic recycle")
	assert.Empty(t, applied)
	assert.Empty(t, errs)
}

func TestSystemDoctorDaemons_FreshHeartbeatFileUnderSandboxEPERM_ReportsPass(t *testing.T) {
	root := setupInitializedDoctorProject(t)
	currentBin := overseer.CurrentBinaryFingerprint()

	require.NoError(t, overseer.WriteOverseerStatusFile(root, overseer.OverseerStatusSnapshot{
		OverseerPID: 92000,
		ProjectRoot: root,
		UpdatedAt:   time.Now().UTC(),
		Binary:      currentBin,
		Daemons: []overseer.DaemonStatus{
			{
				Name:          "scheduler",
				DesiredState:  overseer.DesiredStateEnabled,
				ActualState:   overseer.ActualStateRunning,
				PID:           92001,
				Supervised:    true,
				BinaryPath:    currentBin.Path,
				BinaryVersion: currentBin.Version,
				BinaryMtime:   currentBin.Mtime,
				BinarySHA256:  currentBin.SHA256,
			},
			{
				Name:          "ambient",
				DesiredState:  overseer.DesiredStateEnabled,
				ActualState:   overseer.ActualStateRunning,
				PID:           92002,
				Supervised:    true,
				BinaryPath:    currentBin.Path,
				BinaryVersion: currentBin.Version,
				BinaryMtime:   currentBin.Mtime,
				BinarySHA256:  currentBin.SHA256,
			},
		},
	}))

	restoreIPC := overseer.SetIPCSendHookForTest(func(context.Context, *overseer.IPCClient, overseer.IPCRequest) (*overseer.IPCResponse, error) {
		return nil, fmt.Errorf("dial overseer socket: %w", syscall.EPERM)
	})
	defer restoreIPC()

	restoreProc := overseer.SetProbeProcessHookForTest(func(pid int) (overseer.ProcessProbeState, error) {
		return overseer.ProcessStateUnverifiable, syscall.EPERM
	})
	defer restoreProc()

	chk := checkDoctorDaemons(context.Background(), root)
	assert.Equal(t, DoctorStatusPass, chk.Status)
	assert.Contains(t, chk.Detail, "verified via heartbeat file")
	assert.Contains(t, chk.Detail, "2 enabled daemon(s) healthy on current binary")
	assert.Empty(t, chk.Remediation)
}

func TestSystemDoctorDaemons_GenuineDeadOverseer_ReportsWarnWithRecycleRemediation(t *testing.T) {
	root := setupInitializedDoctorProject(t)

	// Stale heartbeat file + confirmed dead PID
	require.NoError(t, overseer.WriteOverseerStatusFile(root, overseer.OverseerStatusSnapshot{
		OverseerPID: 93000,
		ProjectRoot: root,
		UpdatedAt:   time.Now().UTC().Add(-5 * time.Minute),
	}))

	restoreIPC := overseer.SetIPCSendHookForTest(func(context.Context, *overseer.IPCClient, overseer.IPCRequest) (*overseer.IPCResponse, error) {
		return nil, os.ErrNotExist
	})
	defer restoreIPC()

	restoreProc := overseer.SetProbeProcessHookForTest(func(pid int) (overseer.ProcessProbeState, error) {
		return overseer.ProcessStateDead, syscall.ESRCH
	})
	defer restoreProc()

	chk := checkDoctorDaemons(context.Background(), root)
	assert.Equal(t, DoctorStatusWarn, chk.Status)
	assert.Equal(t, "overseer daemon is not running", chk.Detail)
	assert.Contains(t, chk.Remediation, "daemon recycle")
}
