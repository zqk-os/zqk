package daemon

import (
	"context"
	"encoding/json"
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

func TestDaemonStatus_SandboxEPERMWithLockfile_NeverClaimsUnsupervisedOrRecommendsRecycle(t *testing.T) {
	projectRoot := setupTestProject(t)

	// Simulate overseer.lock recording a PID whose liveness cannot be verified due to EPERM,
	// plus running daemon locks for scheduler and ambient (the exact #2865 Seatbelt scenario).
	overseerLockPath := singleton.LockFilePath(projectRoot, "overseer")
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(overseerLockPath)))
	require.NoError(t, fileutil.WriteFile(
		overseerLockPath,
		[]byte(fmt.Sprintf("pid: 81000\ndaemon: overseer\nproject_root: %s\nstarted_at: %s\n", projectRoot, time.Now().UTC().Format(time.RFC3339))),
		paths.FilePerm644,
	))

	releaseSched, err := singleton.Guard(projectRoot, "scheduler")
	require.NoError(t, err)
	defer releaseSched()

	releaseAmb, err := singleton.Guard(projectRoot, "ambient")
	require.NoError(t, err)
	defer releaseAmb()

	restoreIPC := overseer.SetIPCSendHookForTest(func(context.Context, *overseer.IPCClient, overseer.IPCRequest) (*overseer.IPCResponse, error) {
		return nil, fmt.Errorf("dial overseer socket: %w", syscall.EPERM)
	})
	defer restoreIPC()

	restoreProc := overseer.SetProbeProcessHookForTest(func(pid int) (overseer.ProcessProbeState, error) {
		return overseer.ProcessStateUnverifiable, syscall.EPERM
	})
	defer restoreProc()

	out, err := executeDaemonCmd(t, projectRoot, "status", "--format", "json")
	require.NoError(t, err)

	lower := strings.ToLower(out)
	assert.NotContains(t, lower, "unsupervised", "sandboxed status must never claim daemons are unsupervised")
	assert.NotContains(t, lower, "not running", "sandboxed status must never claim overseer is not running")
	assert.NotContains(t, lower, "recycle", "sandboxed status must never recommend daemon recycle")

	var payload struct {
		OverseerStatus              string                  `json:"overseer_status"`
		InspectionDenied            bool                    `json:"inspection_denied"`
		InspectionNote              string                  `json:"inspection_note"`
		OverseerPID                 int                     `json:"overseer_pid"`
		UnsupervisedDaemonsDetected bool                    `json:"unsupervised_daemons_detected"`
		AdoptHint                   string                  `json:"adopt_hint"`
		Daemons                     []overseer.DaemonStatus `json:"daemons"`
	}
	require.NoError(t, json.Unmarshal([]byte(out), &payload))

	assert.Equal(t, "unknown", payload.OverseerStatus)
	assert.True(t, payload.InspectionDenied)
	assert.Equal(t, 81000, payload.OverseerPID)
	assert.Contains(t, payload.InspectionNote, "pid 81000 recorded in the lock file; liveness not checkable here")
	assert.False(t, payload.UnsupervisedDaemonsDetected)
	assert.Empty(t, payload.AdoptHint)

	byName := make(map[string]overseer.DaemonStatus, len(payload.Daemons))
	for _, d := range payload.Daemons {
		byName[d.Name] = d
	}
	assert.Equal(t, overseer.FormatSupervisionUnverifiableState(os.Getpid()), byName["scheduler"].ActualState)
	assert.Equal(t, overseer.FormatSupervisionUnverifiableState(os.Getpid()), byName["ambient"].ActualState)
	assert.Equal(t, overseer.ActualStateUnknown, byName["steward"].ActualState)
}

func TestDaemonStatus_FreshHeartbeatFileUnderSandboxEPERM_ConfirmsSupervised(t *testing.T) {
	projectRoot := setupTestProject(t)
	currentBin := overseer.CurrentBinaryFingerprint()

	require.NoError(t, overseer.WriteOverseerStatusFile(projectRoot, overseer.OverseerStatusSnapshot{
		OverseerPID: 82000,
		ProjectRoot: projectRoot,
		UpdatedAt:   time.Now().UTC(),
		Binary:      currentBin,
		Daemons: []overseer.DaemonStatus{
			{
				Name:          "scheduler",
				DesiredState:  overseer.DesiredStateEnabled,
				ActualState:   overseer.ActualStateRunning,
				PID:           82001,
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
				PID:           82002,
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

	out, err := executeDaemonCmd(t, projectRoot, "status", "--format", "json")
	require.NoError(t, err)

	lower := strings.ToLower(out)
	assert.NotContains(t, lower, "unsupervised")
	assert.NotContains(t, lower, "not running")
	assert.NotContains(t, lower, "recycle")

	var payload struct {
		OverseerRunning bool                    `json:"overseer_running"`
		OverseerStatus  string                  `json:"overseer_status"`
		OverseerSource  string                  `json:"overseer_source"`
		OverseerPID     int                     `json:"overseer_pid"`
		InspectionNote  string                  `json:"inspection_note"`
		Daemons         []overseer.DaemonStatus `json:"daemons"`
	}
	require.NoError(t, json.Unmarshal([]byte(out), &payload))

	assert.True(t, payload.OverseerRunning)
	assert.Equal(t, "running", payload.OverseerStatus)
	assert.Equal(t, "heartbeat_file", payload.OverseerSource)
	assert.Equal(t, 82000, payload.OverseerPID)
	assert.Contains(t, payload.InspectionNote, "heartbeat file")
	require.Len(t, payload.Daemons, 2)
	for _, d := range payload.Daemons {
		assert.True(t, d.Supervised)
		assert.Equal(t, overseer.ActualStateRunning, d.ActualState)
	}
}

func TestDaemonStatus_GenuineDeadOverseer_StillReportsStoppedAndRecommendsRecycle(t *testing.T) {
	projectRoot := setupTestProject(t)

	// Stale heartbeat file + dead lockfile PID + standalone daemon lock
	require.NoError(t, overseer.WriteOverseerStatusFile(projectRoot, overseer.OverseerStatusSnapshot{
		OverseerPID: 83000,
		ProjectRoot: projectRoot,
		UpdatedAt:   time.Now().UTC().Add(-5 * time.Minute),
	}))
	releaseSched, err := singleton.Guard(projectRoot, "scheduler")
	require.NoError(t, err)
	defer releaseSched()

	restoreIPC := overseer.SetIPCSendHookForTest(func(context.Context, *overseer.IPCClient, overseer.IPCRequest) (*overseer.IPCResponse, error) {
		return nil, os.ErrNotExist
	})
	defer restoreIPC()

	restoreProc := overseer.SetProbeProcessHookForTest(func(pid int) (overseer.ProcessProbeState, error) {
		return overseer.ProcessStateDead, syscall.ESRCH
	})
	defer restoreProc()

	out, err := executeDaemonCmd(t, projectRoot, "status", "--format", "json")
	require.NoError(t, err)

	var payload struct {
		OverseerRunning             bool                    `json:"overseer_running"`
		OverseerStatus              string                  `json:"overseer_status"`
		UnsupervisedDaemonsDetected bool                    `json:"unsupervised_daemons_detected"`
		AdoptHint                   string                  `json:"adopt_hint"`
		Daemons                     []overseer.DaemonStatus `json:"daemons"`
	}
	require.NoError(t, json.Unmarshal([]byte(out), &payload))

	assert.False(t, payload.OverseerRunning)
	assert.Equal(t, "stopped", payload.OverseerStatus)
	assert.True(t, payload.UnsupervisedDaemonsDetected)
	assert.Contains(t, payload.AdoptHint, "recycle")
}
