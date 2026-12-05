package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/daemon/overseer"
	"gopkg.in/yaml.v3"
)

type mockTopInspector struct {
	metricsByPID map[int]overseer.ProcessMetrics
	testProcs    int
}

func (m *mockTopInspector) InspectProcess(_ context.Context, pid int) (overseer.ProcessMetrics, error) {
	return m.metricsByPID[pid], nil
}

func (m *mockTopInspector) CountTestProcesses(_ context.Context) (int, error) {
	return m.testProcs, nil
}

func executeDaemonTopCmd(t *testing.T, projectRoot string, inspector overseer.ProcessInspector, args ...string) (string, error) {
	t.Helper()
	root := NewDaemonCmd()
	if inspector != nil {
		// Replace the default top subcommand with an inspector-injected one for deterministic tests.
		for _, sub := range root.Commands() {
			if sub.Name() == "top" {
				root.RemoveCommand(sub)
				break
			}
		}
		root.AddCommand(newTopCmdWithInspector(inspector))
	}

	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&out)
	cli.SetContext(root, cli.ContextForProjectRoot(projectRoot))
	root.SetArgs(append([]string{"top"}, args...))
	err := root.ExecuteContext(pkgctx.WithCommandOutputWriter(context.Background(), &out))
	return out.String(), err
}

func TestDaemonTopCommandRegistered(t *testing.T) {
	cmd := NewDaemonCmd()
	sub, _, err := cmd.Find([]string{"top"})
	require.NoError(t, err)
	require.NotNil(t, sub)
	assert.Equal(t, "top", sub.Name())
	assert.NotNil(t, sub.Flags().Lookup("format"))
}

func TestDaemonTopOfflineFormats(t *testing.T) {
	projectRoot := t.TempDir()
	inspector := &mockTopInspector{
		testProcs: 3,
	}

	// 1. Default table format
	tableOut, err := executeDaemonTopCmd(t, projectRoot, inspector)
	require.NoError(t, err)
	assert.Contains(t, tableOut, "DAEMON")
	assert.Contains(t, tableOut, "scheduler")
	assert.Contains(t, tableOut, "test_procs=3")

	// 2. JSON format
	jsonOut, err := executeDaemonTopCmd(t, projectRoot, inspector, "--format", "json")
	require.NoError(t, err)
	var snapJSON overseer.HostResourceSnapshot
	require.NoError(t, json.Unmarshal([]byte(jsonOut), &snapJSON))
	assert.Equal(t, 3, snapJSON.TestProcessCount)
	assert.NotEmpty(t, snapJSON.Daemons)

	// 3. YAML format
	yamlOut, err := executeDaemonTopCmd(t, projectRoot, inspector, "--format", "yaml")
	require.NoError(t, err)
	var snapYAML overseer.HostResourceSnapshot
	require.NoError(t, yaml.Unmarshal([]byte(yamlOut), &snapYAML))
	assert.Equal(t, 3, snapYAML.TestProcessCount)
	assert.NotEmpty(t, snapYAML.Daemons)

	// 4. Unknown daemon target returns error
	_, err = executeDaemonTopCmd(t, projectRoot, inspector, "does-not-exist")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not found in registry")
}

func TestDaemonTopOnlineWithWarnings(t *testing.T) {
	projectRoot := setupTestProject(t)

	setupMockIPCServerWithHandler(t, projectRoot, func(req overseer.IPCRequest) overseer.IPCResponse {
		if req.Action == "status" {
			return overseer.IPCResponse{
				Success: true,
				Daemons: []overseer.DaemonStatus{
					{
						Name:         "scheduler",
						DesiredState: overseer.DesiredStateEnabled,
						ActualState:  overseer.ActualStateRunning,
						PID:          4242,
						Supervised:   true,
					},
					{
						Name:         "ambient",
						DesiredState: overseer.DesiredStateEnabled,
						ActualState:  overseer.ActualStateRunning,
						PID:          4343,
						Supervised:   true,
					},
				},
			}
		}
		return overseer.IPCResponse{Success: true}
	})

	inspector := &mockTopInspector{
		metricsByPID: map[int]overseer.ProcessMetrics{
			4242: {
				RSSBytes:          overseer.ResourceWarningRSSBytesThreshold + (256 * 1024 * 1024),
				CPUPercent:        78.3,
				OpenFDs:           120,
				ChildProcessCount: overseer.ResourceWarningChildProcessThreshold + 8,
			},
			4343: {
				RSSBytes:          32 * 1024 * 1024,
				CPUPercent:        1.5,
				OpenFDs:           16,
				ChildProcessCount: 2,
			},
		},
		testProcs: overseer.ResourceWarningTestProcessThreshold + 5,
	}

	// Table output shows metrics and warnings
	tableOut, err := executeDaemonTopCmd(t, projectRoot, inspector, "--format", "table")
	require.NoError(t, err)
	assert.Contains(t, tableOut, "scheduler")
	assert.Contains(t, tableOut, "4242")
	assert.Contains(t, tableOut, "78.3%")
	assert.Contains(t, tableOut, "WARNINGS:")
	assert.Contains(t, tableOut, "possible test fork-bomb")

	// JSON output captures exact structured fields and warnings
	jsonOut, err := executeDaemonTopCmd(t, projectRoot, inspector, "--format", "json")
	require.NoError(t, err)
	var snap overseer.HostResourceSnapshot
	require.NoError(t, json.Unmarshal([]byte(jsonOut), &snap))
	require.Len(t, snap.Daemons, 2)
	assert.Equal(t, 42, snap.TotalChildProcs)
	assert.Equal(t, 21, snap.TestProcessCount)
	assert.GreaterOrEqual(t, len(snap.Warnings), 2)
}
