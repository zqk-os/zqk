package daemon

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/daemon/overseer"
	"gopkg.in/yaml.v3"
)

func sampleMixedDaemonStatuses(current overseer.BinaryFingerprint) []overseer.DaemonStatus {
	oldTime := time.Now().Add(-2 * time.Hour)
	now := time.Now()
	return []overseer.DaemonStatus{
		{
			Name:          "enabled-fresh",
			DesiredState:  overseer.DesiredStateEnabled,
			ActualState:   overseer.ActualStateRunning,
			PID:           1001,
			Supervised:    true,
			StartedAt:     now,
			BinaryPath:    current.Path,
			BinaryVersion: current.Version,
			BinaryMtime:   current.Mtime,
			BinarySHA256:  current.SHA256,
		},
		{
			Name:          "enabled-stale",
			DesiredState:  overseer.DesiredStateEnabled,
			ActualState:   overseer.ActualStateRunning,
			PID:           1002,
			Supervised:    true,
			StartedAt:     oldTime,
			BinaryPath:    "/old/bin/zqk",
			BinaryVersion: "v0.0.1-old",
			BinaryMtime:   oldTime.Unix(),
			BinarySHA256:  "deadbeef0001",
		},
		{
			Name:         "disabled-stopped",
			DesiredState: overseer.DesiredStateDisabled,
			ActualState:  overseer.ActualStateStopped,
			PID:          0,
			Supervised:   false,
		},
		{
			Name:          "disabled-stale",
			DesiredState:  overseer.DesiredStateDisabled,
			ActualState:   overseer.ActualStateRunning,
			PID:           1004,
			Supervised:    true,
			StartedAt:     oldTime,
			BinaryPath:    "/old/bin/zqk",
			BinaryVersion: "v0.0.1-old",
			BinaryMtime:   oldTime.Unix(),
			BinarySHA256:  "deadbeef0002",
		},
	}
}

func setupMixedDaemonMockIPC(t *testing.T, projectRoot string) {
	t.Helper()
	current := overseer.CurrentBinaryFingerprint()
	setupMockIPCServerWithHandler(t, projectRoot, func(req overseer.IPCRequest) overseer.IPCResponse {
		all := sampleMixedDaemonStatuses(current)
		if req.Target != "" {
			var matched []overseer.DaemonStatus
			for _, st := range all {
				if st.Name == req.Target {
					matched = append(matched, st)
				}
			}
			return overseer.IPCResponse{Success: true, Daemons: matched}
		}
		return overseer.IPCResponse{Success: true, Daemons: all}
	})
}

func daemonNames(statuses []overseer.DaemonStatus) []string {
	names := make([]string, 0, len(statuses))
	for _, st := range statuses {
		names = append(names, st.Name)
	}
	return names
}

func TestDaemonStatusFilters_DefaultUnfiltered(t *testing.T) {
	projectRoot := setupTestProject(t)
	setupMixedDaemonMockIPC(t, projectRoot)

	out, err := executeDaemonCmd(t, projectRoot, "status", "--format", "json")
	require.NoError(t, err)

	var payload struct {
		OverseerRunning      bool                    `json:"overseer_running"`
		StaleDaemonsDetected bool                    `json:"stale_daemons_detected"`
		Daemons              []overseer.DaemonStatus `json:"daemons"`
	}
	require.NoError(t, json.Unmarshal([]byte(out), &payload))

	assert.True(t, payload.OverseerRunning)
	assert.True(t, payload.StaleDaemonsDetected)
	assert.Equal(t, []string{"enabled-fresh", "enabled-stale", "disabled-stopped", "disabled-stale"}, daemonNames(payload.Daemons))
}

func TestDaemonStatusFilters_EnabledOnly(t *testing.T) {
	projectRoot := setupTestProject(t)
	setupMixedDaemonMockIPC(t, projectRoot)

	out, err := executeDaemonCmd(t, projectRoot, "status", "--enabled-only", "--format", "json")
	require.NoError(t, err)

	var payload struct {
		Daemons []overseer.DaemonStatus `json:"daemons"`
	}
	require.NoError(t, json.Unmarshal([]byte(out), &payload))

	assert.Equal(t, []string{"enabled-fresh", "enabled-stale"}, daemonNames(payload.Daemons))
	for _, d := range payload.Daemons {
		assert.Equal(t, overseer.DesiredStateEnabled, d.DesiredState)
	}
}

func TestDaemonStatusFilters_StaleOnly(t *testing.T) {
	projectRoot := setupTestProject(t)
	setupMixedDaemonMockIPC(t, projectRoot)

	out, err := executeDaemonCmd(t, projectRoot, "status", "--stale-only", "--format", "json")
	require.NoError(t, err)

	var payload struct {
		StaleDaemonsDetected bool                    `json:"stale_daemons_detected"`
		Daemons              []overseer.DaemonStatus `json:"daemons"`
	}
	require.NoError(t, json.Unmarshal([]byte(out), &payload))

	assert.True(t, payload.StaleDaemonsDetected)
	assert.Equal(t, []string{"enabled-stale", "disabled-stale"}, daemonNames(payload.Daemons))
	for _, d := range payload.Daemons {
		assert.True(t, d.StaleBinary)
	}
}

func TestDaemonStatusFilters_CombinedEnabledAndStale(t *testing.T) {
	projectRoot := setupTestProject(t)
	setupMixedDaemonMockIPC(t, projectRoot)

	out, err := executeDaemonCmd(t, projectRoot, "status", "--enabled-only", "--stale-only", "--format", "json")
	require.NoError(t, err)

	var payload struct {
		StaleDaemonsDetected bool                    `json:"stale_daemons_detected"`
		Daemons              []overseer.DaemonStatus `json:"daemons"`
	}
	require.NoError(t, json.Unmarshal([]byte(out), &payload))

	assert.True(t, payload.StaleDaemonsDetected)
	assert.Equal(t, []string{"enabled-stale"}, daemonNames(payload.Daemons))
	assert.Equal(t, overseer.DesiredStateEnabled, payload.Daemons[0].DesiredState)
	assert.True(t, payload.Daemons[0].StaleBinary)
}

func TestDaemonStatusFilters_WithPositionalDaemonArg(t *testing.T) {
	projectRoot := setupTestProject(t)
	setupMixedDaemonMockIPC(t, projectRoot)

	// Target matches positional name AND --enabled-only
	out, err := executeDaemonCmd(t, projectRoot, "status", "enabled-stale", "--enabled-only", "--stale-only", "--format", "json")
	require.NoError(t, err)

	var matched struct {
		Daemons []overseer.DaemonStatus `json:"daemons"`
	}
	require.NoError(t, json.Unmarshal([]byte(out), &matched))
	assert.Equal(t, []string{"enabled-stale"}, daemonNames(matched.Daemons))

	// Target matches positional name but is filtered out by --enabled-only
	out, err = executeDaemonCmd(t, projectRoot, "status", "disabled-stale", "--enabled-only", "--format", "json")
	require.NoError(t, err)

	var empty struct {
		Daemons []overseer.DaemonStatus `json:"daemons"`
	}
	require.NoError(t, json.Unmarshal([]byte(out), &empty))
	assert.NotNil(t, empty.Daemons)
	assert.Empty(t, empty.Daemons)
}

func TestDaemonStatusFilters_EmptyMatchAcrossFormats(t *testing.T) {
	projectRoot := setupTestProject(t)
	current := overseer.CurrentBinaryFingerprint()

	// Only a single disabled, non-stale daemon
	setupMockIPCServerWithHandler(t, projectRoot, func(req overseer.IPCRequest) overseer.IPCResponse {
		return overseer.IPCResponse{
			Success: true,
			Daemons: []overseer.DaemonStatus{
				{
					Name:          "disabled-fresh",
					DesiredState:  overseer.DesiredStateDisabled,
					ActualState:   overseer.ActualStateStopped,
					BinaryPath:    current.Path,
					BinaryVersion: current.Version,
					BinaryMtime:   current.Mtime,
					BinarySHA256:  current.SHA256,
				},
			},
		}
	})

	// JSON format must emit an empty array [] rather than null
	jsonOut, err := executeDaemonCmd(t, projectRoot, "status", "--enabled-only", "--format", "json")
	require.NoError(t, err)
	assert.Contains(t, jsonOut, `"daemons": []`)

	var jsonPayload struct {
		StaleDaemonsDetected bool                    `json:"stale_daemons_detected"`
		Daemons              []overseer.DaemonStatus `json:"daemons"`
	}
	require.NoError(t, json.Unmarshal([]byte(jsonOut), &jsonPayload))
	assert.False(t, jsonPayload.StaleDaemonsDetected)
	assert.NotNil(t, jsonPayload.Daemons)
	assert.Empty(t, jsonPayload.Daemons)

	// YAML format must emit daemons: []
	yamlOut, err := executeDaemonCmd(t, projectRoot, "status", "--stale-only", "--format", "yaml")
	require.NoError(t, err)
	assert.Contains(t, yamlOut, "daemons: []")

	var yamlPayload map[string]any
	require.NoError(t, yaml.Unmarshal([]byte(yamlOut), &yamlPayload))
	daemonsVal, ok := yamlPayload["daemons"].([]any)
	require.True(t, ok, "yaml daemons field should be an empty list")
	assert.Empty(t, daemonsVal)

	// Table format must succeed cleanly without panicking
	tableOut, err := executeDaemonCmd(t, projectRoot, "status", "--enabled-only", "--stale-only", "--format", "table")
	require.NoError(t, err)
	assert.NotContains(t, tableOut, "disabled-fresh")
}

func TestDaemonStatusFilters_OfflineRegistry(t *testing.T) {
	projectRoot := setupTestProject(t)

	_, err := executeDaemonCmd(t, projectRoot, "add", "offline-enabled", "--enabled", "--", "echo", "hi")
	require.NoError(t, err)
	_, err = executeDaemonCmd(t, projectRoot, "add", "offline-disabled", "--", "echo", "hi")
	require.NoError(t, err)

	out, err := executeDaemonCmd(t, projectRoot, "status", "--enabled-only", "--format", "json")
	require.NoError(t, err)

	var payload struct {
		Daemons []overseer.DaemonStatus `json:"daemons"`
	}
	require.NoError(t, json.Unmarshal([]byte(out), &payload))

	names := daemonNames(payload.Daemons)
	assert.Contains(t, names, "offline-enabled")
	assert.NotContains(t, names, "offline-disabled")
	for _, d := range payload.Daemons {
		assert.Equal(t, overseer.DesiredStateEnabled, d.DesiredState)
	}
}

func TestDaemonStatusStrict_HealthyPasses(t *testing.T) {
	projectRoot := setupTestProject(t)
	current := overseer.CurrentBinaryFingerprint()

	setupMockIPCServerWithHandler(t, projectRoot, func(_ overseer.IPCRequest) overseer.IPCResponse {
		return overseer.IPCResponse{
			Success: true,
			Daemons: []overseer.DaemonStatus{
				{
					Name:          "scheduler",
					DesiredState:  overseer.DesiredStateEnabled,
					ActualState:   overseer.ActualStateRunning,
					Supervised:    true,
					PID:           1234,
					BinaryPath:    current.Path,
					BinaryVersion: current.Version,
					BinaryMtime:   current.Mtime,
					BinarySHA256:  current.SHA256,
				},
				{
					Name:         "mcp",
					DesiredState: overseer.DesiredStateDisabled,
					ActualState:  overseer.ActualStateStopped,
				},
			},
		}
	})

	out, err := executeDaemonCmd(t, projectRoot, "status", "--strict", "--format", "json")
	require.NoError(t, err)
	assert.Contains(t, out, `"overseer_running": true`)
}

func TestDaemonStatusStrict_FailsOnStoppedEnabledOrStaleBinary(t *testing.T) {
	t.Run("fails when enabled daemon is stopped", func(t *testing.T) {
		projectRoot := setupTestProject(t)
		setupMockIPCServerWithHandler(t, projectRoot, func(_ overseer.IPCRequest) overseer.IPCResponse {
			return overseer.IPCResponse{
				Success: true,
				Daemons: []overseer.DaemonStatus{
					{
						Name:         "scheduler",
						DesiredState: overseer.DesiredStateEnabled,
						ActualState:  overseer.ActualStateStopped,
					},
				},
			}
		})

		out, err := executeDaemonCmd(t, projectRoot, "status", "--strict", "--format", "json")
		require.Error(t, err)
		assert.Contains(t, err.Error(), `enabled daemon "scheduler" is stopped`)
		assert.Contains(t, out, `"scheduler"`)
	})

	t.Run("fails when running daemon is on stale binary", func(t *testing.T) {
		projectRoot := setupTestProject(t)
		setupMockIPCServerWithHandler(t, projectRoot, func(_ overseer.IPCRequest) overseer.IPCResponse {
			return overseer.IPCResponse{
				Success: true,
				Daemons: []overseer.DaemonStatus{
					{
						Name:          "ambient",
						DesiredState:  overseer.DesiredStateEnabled,
						ActualState:   overseer.ActualStateRunning,
						Supervised:    true,
						PID:           2345,
						BinaryPath:    "/old/zqk",
						BinaryVersion: "v0.0.1-stale",
						BinarySHA256:  "0000000000000000000000000000000000000000000000000000000000000000",
					},
				},
			}
		})

		_, err := executeDaemonCmd(t, projectRoot, "status", "--strict", "--enabled-only", "--format", "json")
		require.Error(t, err)
		assert.Contains(t, err.Error(), `daemon "ambient" is running on a stale binary`)
	})

	t.Run("fails when overseer is offline", func(t *testing.T) {
		projectRoot := setupTestProject(t)
		_, err := executeDaemonCmd(t, projectRoot, "add", "offline-enabled", "--enabled", "--", "echo", "hi")
		require.NoError(t, err)

		_, err = executeDaemonCmd(t, projectRoot, "status", "--strict", "--format", "json")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "overseer is not running")
		assert.Contains(t, err.Error(), `enabled daemon "offline-enabled" is stopped`)
	})
}
