package daemon

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	daemonpkg "github.com/zqk-os/zqk/pkg/daemon"
	"github.com/zqk-os/zqk/pkg/daemon/overseer"
	"github.com/zqk-os/zqk/pkg/paths"
)

func withMockTopSamplers(t *testing.T, samples []daemonpkg.ProcessSample, fdMap map[int]int) {
	t.Helper()
	origSampler := topProcessSampler
	origFD := topFDCounter
	origNow := topNowFunc
	t.Cleanup(func() {
		topProcessSampler = origSampler
		topFDCounter = origFD
		topNowFunc = origNow
	})

	topProcessSampler = func(ctx context.Context) ([]daemonpkg.ProcessSample, error) {
		return samples, nil
	}
	topFDCounter = func(ctx context.Context, pid int) int {
		if v, ok := fdMap[pid]; ok {
			return v
		}
		return 0
	}
	topNowFunc = func() time.Time {
		return time.Date(2026, 12, 5, 3, 45, 0, 0, time.UTC)
	}
}

func TestDaemonTop_JSONOutputWithMockedSampler(t *testing.T) {
	projectRoot := setupTestProject(t)

	setupMockIPCServerWithHandler(t, projectRoot, func(req overseer.IPCRequest) overseer.IPCResponse {
		return overseer.IPCResponse{
			Success: true,
			Daemons: []overseer.DaemonStatus{
				{
					Name:          "scheduler",
					DesiredState:  overseer.DesiredStateEnabled,
					ActualState:   overseer.ActualStateRunning,
					PID:           3100,
					Supervised:    true,
					BinaryPath:    "/old/bin/zqk",
					BinaryVersion: "v0.10.0-old",
					BinaryMtime:   time.Now().Add(-1 * time.Hour).Unix(),
					BinarySHA256:  "oldhash",
				},
				{
					Name:         "ambient",
					DesiredState: overseer.DesiredStateEnabled,
					ActualState:  overseer.ActualStateRunning,
					PID:          3200,
					Supervised:   true,
				},
			},
		}
	})

	withMockTopSamplers(t, []daemonpkg.ProcessSample{
		{PID: 3100, PPID: 3000, CPUPercent: 1.8, RSSKiB: 30720, Command: "/bin/zqk"},
		{PID: 3101, PPID: 3100, CPUPercent: 0.4, RSSKiB: 10240, Command: "/bin/child"},
		{PID: 3200, PPID: 3000, CPUPercent: 0.7, RSSKiB: 20480, Command: "/bin/zqk"},
		{PID: 9001, PPID: 1, CPUPercent: 5.0, RSSKiB: 15360, Command: "/tmp/pkg1.test"},
		{PID: 9002, PPID: 1, CPUPercent: 5.0, RSSKiB: 15360, Command: "/tmp/pkg2.test"},
		{PID: 9003, PPID: 1, CPUPercent: 5.0, RSSKiB: 15360, Command: "/tmp/pkg3.test"},
		{PID: 9004, PPID: 1, CPUPercent: 5.0, RSSKiB: 15360, Command: "/tmp/pkg4.test"},
	}, map[int]int{
		3100: 24,
		3200: 16,
	})

	out, err := executeDaemonCmd(t, projectRoot, "top", "-f", "json", "--warn-test-procs", "4")
	require.NoError(t, err)

	var report daemonpkg.TopReport
	require.NoError(t, json.Unmarshal([]byte(out), &report))

	assert.True(t, report.OverseerRunning)
	require.Len(t, report.Daemons, 2)

	assert.Equal(t, "scheduler", report.Daemons[0].Name)
	assert.Equal(t, 3100, report.Daemons[0].PID)
	assert.Equal(t, 1.8, report.Daemons[0].CPUPercent)
	assert.Equal(t, 30.0, report.Daemons[0].RSSMB)
	assert.Equal(t, 24, report.Daemons[0].OpenFDs)
	assert.Equal(t, []int{3101}, report.Daemons[0].ChildPIDs)
	assert.True(t, report.Daemons[0].StaleBinary)

	assert.Equal(t, "ambient", report.Daemons[1].Name)
	assert.Equal(t, 3200, report.Daemons[1].PID)
	assert.Equal(t, 20.0, report.Daemons[1].RSSMB)
	assert.Equal(t, 16, report.Daemons[1].OpenFDs)

	assert.Equal(t, 4, report.TestPressure.TestProcessCount)
	assert.Equal(t, 60.0, report.TestPressure.TestProcessRSSMB)
	assert.Equal(t, daemonpkg.PressureLevelElevated, report.TestPressure.PressureLevel)
}

func TestDaemonTop_TableOutputWithMockedSampler(t *testing.T) {
	projectRoot := setupTestProject(t)

	setupMockIPCServerWithHandler(t, projectRoot, func(req overseer.IPCRequest) overseer.IPCResponse {
		return overseer.IPCResponse{
			Success: true,
			Daemons: []overseer.DaemonStatus{
				{
					Name:          "scheduler",
					DesiredState:  overseer.DesiredStateEnabled,
					ActualState:   overseer.ActualStateRunning,
					PID:           4100,
					Supervised:    true,
					BinaryPath:    "/old/bin/zqk",
					BinaryVersion: "v0.9.0-stale",
					BinaryMtime:   time.Now().Add(-2 * time.Hour).Unix(),
					BinarySHA256:  "stalehash0000",
				},
			},
		}
	})

	withMockTopSamplers(t, []daemonpkg.ProcessSample{
		{PID: 4100, PPID: 4000, CPUPercent: 2.5, RSSKiB: 51200, Command: "/bin/zqk"},
		{PID: 4105, PPID: 4100, CPUPercent: 0.1, RSSKiB: 4096, Command: "/bin/sub"},
	}, map[int]int{
		4100: 19,
	})

	out, err := executeDaemonCmd(t, projectRoot, "top", "-f", "table")
	require.NoError(t, err)

	assert.Contains(t, out, "Overseer: running")
	assert.Contains(t, out, "DAEMON")
	assert.Contains(t, out, "RSS(MB)")
	assert.Contains(t, out, "scheduler")
	assert.Contains(t, out, "4100")
	assert.Contains(t, out, "50.0")
	assert.Contains(t, out, "19")
	assert.Contains(t, out, "1 [4105]")
	assert.Contains(t, out, "Host .test Pressure: OK")
	assert.Contains(t, out, paths.CLIUsage("daemon", "recycle"))
}

func TestDaemonTop_StoppedDaemonsGracefulHandling(t *testing.T) {
	projectRoot := setupTestProject(t)

	withMockTopSamplers(t, []daemonpkg.ProcessSample{}, map[int]int{})

	out, err := executeDaemonCmd(t, projectRoot, "top", "-f", "json")
	require.NoError(t, err)

	var report daemonpkg.TopReport
	require.NoError(t, json.Unmarshal([]byte(out), &report))

	assert.False(t, report.OverseerRunning)
	assert.Equal(t, 0, report.Totals.RunningDaemons)
	assert.Equal(t, 0, report.TestPressure.TestProcessCount)
	assert.Equal(t, daemonpkg.PressureLevelOK, report.TestPressure.PressureLevel)

	// Table format also renders cleanly with zero running daemons
	tableOut, err := executeDaemonCmd(t, projectRoot, "top", "-f", "table")
	require.NoError(t, err)
	assert.Contains(t, tableOut, "Overseer: stopped")
	assert.Contains(t, tableOut, "Host .test Pressure: OK")

	// YAML format also works cleanly
	yamlOut, err := executeDaemonCmd(t, projectRoot, "top", "-f", "yaml")
	require.NoError(t, err)
	assert.Contains(t, yamlOut, "overseer_running: false")
	assert.Contains(t, yamlOut, "pressure_level: ok")
}
