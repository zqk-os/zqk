package daemon

import (
	"encoding/json"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/daemon/overseer"
	"github.com/zqk-os/zqk/pkg/daemon/singleton"
	"github.com/zqk-os/zqk/pkg/paths"
)

func TestDaemonStatusOffline_ReportsRunningUnsupervisedDaemon(t *testing.T) {
	projectRoot := setupTestProject(t)

	// Simulate standalone scheduler & ambient daemons holding project-local singleton locks
	releaseSched, err := singleton.Guard(projectRoot, "scheduler")
	require.NoError(t, err)
	defer releaseSched()

	releaseAmb, err := singleton.Guard(projectRoot, "ambient")
	require.NoError(t, err)
	defer releaseAmb()

	out, err := executeDaemonCmd(t, projectRoot, "status", "--format", "json")
	require.NoError(t, err)

	var payload struct {
		OverseerRunning             bool                    `json:"overseer_running"`
		UnsupervisedDaemonsDetected bool                    `json:"unsupervised_daemons_detected"`
		AdoptHint                   string                  `json:"adopt_hint"`
		Daemons                     []overseer.DaemonStatus `json:"daemons"`
	}
	require.NoError(t, json.Unmarshal([]byte(out), &payload))

	assert.False(t, payload.OverseerRunning)
	assert.True(t, payload.UnsupervisedDaemonsDetected)
	assert.NotEmpty(t, payload.AdoptHint)

	byName := make(map[string]overseer.DaemonStatus, len(payload.Daemons))
	for _, d := range payload.Daemons {
		byName[d.Name] = d
	}

	expectedState := overseer.ActualState(fmt.Sprintf("running (unsupervised, pid=%d)", os.Getpid()))

	sched, ok := byName["scheduler"]
	require.True(t, ok, "scheduler must be in default registry status")
	assert.Equal(t, overseer.DesiredStateEnabled, sched.DesiredState)
	assert.Equal(t, expectedState, sched.ActualState)
	assert.Equal(t, os.Getpid(), sched.PID)
	assert.False(t, sched.Supervised)
	assert.Contains(t, sched.Hint, "Running outside overseer")

	amb, ok := byName["ambient"]
	require.True(t, ok, "ambient must be in default registry status")
	assert.Equal(t, overseer.DesiredStateEnabled, amb.DesiredState)
	assert.Equal(t, expectedState, amb.ActualState)
	assert.Equal(t, os.Getpid(), amb.PID)
	assert.False(t, amb.Supervised)

	// Steward is enabled by default but not running -> must remain stopped
	steward, ok := byName["steward"]
	require.True(t, ok, "steward must be in default registry status")
	assert.Equal(t, overseer.DesiredStateEnabled, steward.DesiredState)
	assert.Equal(t, overseer.ActualStateStopped, steward.ActualState)
	assert.Equal(t, 0, steward.PID)
}

func TestDaemonStatusOnline_SurfacesStaleBinaryFlag(t *testing.T) {
	projectRoot := setupTestProject(t)

	setupMockIPCServerWithHandler(t, projectRoot, func(req overseer.IPCRequest) overseer.IPCResponse {
		return overseer.IPCResponse{
			Success: true,
			Daemons: []overseer.DaemonStatus{
				{
					Name:          "scheduler",
					DesiredState:  overseer.DesiredStateEnabled,
					ActualState:   overseer.ActualStateRunning,
					PID:           12345,
					Supervised:    true,
					BinaryPath:    "/old/bin/zqk",
					BinaryVersion: "v0.10.1-old",
					BinaryMtime:   time.Now().Add(-2 * time.Hour).Unix(),
					BinarySHA256:  "deadbeef0000",
				},
			},
		}
	})

	out, err := executeDaemonCmd(t, projectRoot, "status", "--format", "json")
	require.NoError(t, err)

	var payload struct {
		OverseerRunning      bool                    `json:"overseer_running"`
		StaleDaemonsDetected bool                    `json:"stale_daemons_detected"`
		UpgradeHint          string                  `json:"upgrade_hint"`
		Daemons              []overseer.DaemonStatus `json:"daemons"`
	}
	require.NoError(t, json.Unmarshal([]byte(out), &payload))

	assert.True(t, payload.OverseerRunning)
	assert.True(t, payload.StaleDaemonsDetected)
	assert.Contains(t, payload.UpgradeHint, "zqk daemon recycle")
	require.Len(t, payload.Daemons, 1)
	assert.True(t, payload.Daemons[0].StaleBinary)
	assert.True(t, payload.Daemons[0].Supervised)
}

func TestDaemonRecycleStopOnly_CLIOutput(t *testing.T) {
	projectRoot := setupTestProject(t)

	out, err := executeDaemonCmd(t, projectRoot, "recycle", "--stop-only", "--format", "json")
	require.NoError(t, err)

	var payload struct {
		Status           string   `json:"status"`
		ProjectRoot      string   `json:"project_root"`
		StoppedDaemons   []string `json:"stopped_daemons"`
		OverseerStarted  bool     `json:"overseer_started"`
		MCPReconnectNote string   `json:"mcp_reconnect_note"`
	}
	require.NoError(t, json.Unmarshal([]byte(out), &payload))

	assert.Equal(t, "success", payload.Status)
	assert.False(t, payload.OverseerStarted)
	assert.Contains(t, payload.MCPReconnectNote, "zqk mcp serve")
}

func TestDaemonStatusOnline_EmitsAdoptionHintWhenRunningUnsupervised(t *testing.T) {
	projectRoot := setupTestProject(t)

	setupMockIPCServerWithHandler(t, projectRoot, func(req overseer.IPCRequest) overseer.IPCResponse {
		return overseer.IPCResponse{
			Success: true,
			Daemons: []overseer.DaemonStatus{
				{
					Name:         "ambient",
					DesiredState: overseer.DesiredStateEnabled,
					ActualState:  overseer.ActualStateRunning,
					PID:          43210,
					Supervised:   false,
				},
			},
		}
	})

	out, err := executeDaemonCmd(t, projectRoot, "status", "--format", "json")
	require.NoError(t, err)

	var payload struct {
		OverseerRunning             bool                    `json:"overseer_running"`
		UnsupervisedDaemonsDetected bool                    `json:"unsupervised_daemons_detected"`
		AdoptHint                   string                  `json:"adopt_hint"`
		Daemons                     []overseer.DaemonStatus `json:"daemons"`
	}
	require.NoError(t, json.Unmarshal([]byte(out), &payload))

	assert.True(t, payload.OverseerRunning)
	assert.True(t, payload.UnsupervisedDaemonsDetected)
	assert.Contains(t, payload.AdoptHint, paths.CLIUsage("daemon", "recycle"))
	require.Len(t, payload.Daemons, 1)
	assert.False(t, payload.Daemons[0].Supervised)
	assert.Contains(t, payload.Daemons[0].Hint, paths.CLIUsage("daemon", "recycle"))
}
