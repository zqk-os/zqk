package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"
	"time"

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
	inspectCalls atomic.Int32
	countCalls   atomic.Int32
	onCount      func(call int32)
}

func (m *mockTopInspector) InspectProcess(_ context.Context, pid int) (overseer.ProcessMetrics, error) {
	m.inspectCalls.Add(1)
	return m.metricsByPID[pid], nil
}

func (m *mockTopInspector) CountTestProcesses(_ context.Context) (int, error) {
	n := m.countCalls.Add(1)
	if m.onCount != nil {
		m.onCount(n)
	}
	return m.testProcs, nil
}

func executeDaemonTopCmdWithCtx(t *testing.T, ctx context.Context, projectRoot string, inspector overseer.ProcessInspector, args ...string) (string, error) {
	t.Helper()
	if ctx == nil {
		ctx = context.Background()
	}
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
	err := root.ExecuteContext(pkgctx.WithCommandOutputWriter(ctx, &out))
	return out.String(), err
}

func executeDaemonTopCmd(t *testing.T, projectRoot string, inspector overseer.ProcessInspector, args ...string) (string, error) {
	t.Helper()
	return executeDaemonTopCmdWithCtx(t, context.Background(), projectRoot, inspector, args...)
}

func TestDaemonTopCommandRegistered(t *testing.T) {
	cmd := NewDaemonCmd()
	sub, _, err := cmd.Find([]string{"top"})
	require.NoError(t, err)
	require.NotNil(t, sub)
	assert.Equal(t, "top", sub.Name())
	assert.NotNil(t, sub.Flags().Lookup("format"))
	assert.NotNil(t, sub.Flags().Lookup(topFlagMaxRSSMB))
	assert.NotNil(t, sub.Flags().Lookup(topFlagMaxTestProcs))
	assert.NotNil(t, sub.Flags().Lookup(topFlagCount))
	assert.NotNil(t, sub.Flags().Lookup(topFlagInterval))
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

	// Table output shows metrics and warnings; default thresholds (0) do not fail.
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

func TestDaemonTopThresholdAlerts(t *testing.T) {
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
						PID:          5151,
						Supervised:   true,
					},
					{
						Name:         "ambient",
						DesiredState: overseer.DesiredStateEnabled,
						ActualState:  overseer.ActualStateRunning,
						PID:          5252,
						Supervised:   true,
					},
				},
			}
		}
		return overseer.IPCResponse{Success: true}
	})

	inspector := &mockTopInspector{
		metricsByPID: map[int]overseer.ProcessMetrics{
			5151: {RSSBytes: 150 * topBytesPerMiB, CPUPercent: 12.0, OpenFDs: 20, ChildProcessCount: 1},
			5252: {RSSBytes: 100 * topBytesPerMiB, CPUPercent: 4.5, OpenFDs: 10, ChildProcessCount: 0},
		},
		testProcs: 7,
	}

	// Within thresholds -> passes
	out, err := executeDaemonTopCmd(t, projectRoot, inspector, "--max-rss-mb", "300", "--max-test-procs", "10")
	require.NoError(t, err)
	assert.Contains(t, out, "scheduler")
	assert.NotContains(t, out, "threshold breached")

	// --max-rss-mb exceeded -> renders snapshot AND returns actionable non-zero error
	rssOut, err := executeDaemonTopCmd(t, projectRoot, inspector, "--max-rss-mb", "200")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "threshold breached")
	assert.Contains(t, err.Error(), "--max-rss-mb")
	assert.Contains(t, rssOut, "scheduler")
	assert.Contains(t, rssOut, "threshold breached: total managed daemon RSS")

	// --max-test-procs exceeded -> renders JSON snapshot with breach warning AND returns actionable non-zero error
	procOut, err := executeDaemonTopCmd(t, projectRoot, inspector, "--format", "json", "--max-test-procs", "5")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "threshold breached")
	assert.Contains(t, err.Error(), "--max-test-procs")
	// cobra prints "Error: ..." after the JSON snapshot on stderr/out buffer; decode first JSON object.
	dec := json.NewDecoder(strings.NewReader(procOut))
	var snap overseer.HostResourceSnapshot
	require.NoError(t, dec.Decode(&snap))
	assert.Equal(t, 7, snap.TestProcessCount)
	assert.NotEmpty(t, snap.Warnings)
	assert.Contains(t, strings.Join(snap.Warnings, "\n"), "threshold breached: host .test process count 7 exceeds --max-test-procs 5")
}

func TestDaemonTopBoundedCountAndCancellation(t *testing.T) {
	projectRoot := t.TempDir()

	// 1. --count 2 --interval 5ms collects 2 snapshots cleanly
	inspector := &mockTopInspector{testProcs: 2}
	out, err := executeDaemonTopCmd(t, projectRoot, inspector, "--count", "2", "--interval", "5ms")
	require.NoError(t, err)
	assert.Equal(t, int32(2), inspector.countCalls.Load())
	assert.Equal(t, 2, strings.Count(out, "Summary: total_rss="))

	// 2. Respects context cancellation while waiting between snapshots
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cancelInspector := &mockTopInspector{
		testProcs: 1,
		onCount: func(call int32) {
			if call == 1 {
				cancel()
			}
		},
	}
	start := time.Now()
	_, err = executeDaemonTopCmdWithCtx(t, ctx, projectRoot, cancelInspector, "--count", "3", "--interval", "5s")
	require.Error(t, err)
	assert.ErrorIs(t, err, context.Canceled)
	assert.Equal(t, int32(1), cancelInspector.countCalls.Load())
	assert.Less(t, time.Since(start), 2*time.Second)
}

func TestDaemonTopNegativeBoundaryValidation(t *testing.T) {
	projectRoot := t.TempDir()
	inspector := &mockTopInspector{testProcs: 1}

	_, err := executeDaemonTopCmd(t, projectRoot, inspector, "--count", "0")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--count must be >= 1")

	_, err = executeDaemonTopCmd(t, projectRoot, inspector, "--max-rss-mb", "-1")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--max-rss-mb must be a non-negative finite number")

	_, err = executeDaemonTopCmd(t, projectRoot, inspector, "--max-test-procs", "-2")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--max-test-procs must be >= 0")

	_, err = executeDaemonTopCmd(t, projectRoot, inspector, "--interval", "-1s")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--interval must be >= 0")

	// Zero snapshots should have been collected on validation failures.
	assert.Equal(t, int32(0), inspector.countCalls.Load())
}
