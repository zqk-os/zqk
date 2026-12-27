package overseer

import (
	"context"
	"errors"
	"math"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
)

type stubProcessInspector struct {
	mu          sync.Mutex
	metricsByID map[int]ProcessMetrics
	inspectErr  map[int]error
	testProcs   int
	testErr     error
	inspected   []int
}

func (s *stubProcessInspector) InspectProcess(_ context.Context, pid int) (ProcessMetrics, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.inspected = append(s.inspected, pid)
	if err, ok := s.inspectErr[pid]; ok {
		return ProcessMetrics{}, err
	}
	return s.metricsByID[pid], nil
}

func (s *stubProcessInspector) CountTestProcesses(_ context.Context) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.testErr != nil {
		return 0, s.testErr
	}
	return s.testProcs, nil
}

func TestCollectResourceSnapshot_HealthyAndThresholdBoundaries(t *testing.T) {
	inspector := &stubProcessInspector{
		metricsByID: map[int]ProcessMetrics{
			101: {
				RSSBytes:          ResourceWarningRSSBytesThreshold, // exact boundary: no warning
				CPUPercent:        12.5,
				OpenFDs:           42,
				ChildProcessCount: ResourceWarningChildProcessThreshold, // exact boundary: no warning
			},
			202: {
				RSSBytes:          64 * bytesPerMiB,
				CPUPercent:        1.2,
				OpenFDs:           18,
				ChildProcessCount: 3,
			},
		},
		testProcs: ResourceWarningTestProcessThreshold, // exact boundary: no warning
	}

	statuses := []DaemonStatus{
		{Name: "scheduler", PID: 202, ActualState: ActualStateRunning},
		{Name: "ambient", PID: 101, ActualState: ActualStateRunning},
		{Name: "stopped-svc", PID: 0, ActualState: ActualStateStopped},
	}

	snap, err := CollectResourceSnapshot(context.Background(), statuses, inspector)
	require.NoError(t, err)
	require.NotNil(t, snap)
	assert.False(t, snap.CollectedAt.IsZero())
	require.Len(t, snap.Daemons, 3)

	// Sorted alphabetically by daemon name.
	assert.Equal(t, "ambient", snap.Daemons[0].Name)
	assert.Equal(t, 101, snap.Daemons[0].PID)
	assert.Equal(t, uint64(ResourceWarningRSSBytesThreshold), snap.Daemons[0].RSSBytes)
	assert.InDelta(t, 12.5, snap.Daemons[0].CPUPercent, 0.001)
	assert.Equal(t, 42, snap.Daemons[0].OpenFDs)
	assert.Equal(t, 32, snap.Daemons[0].ChildProcessCount)
	assert.Empty(t, snap.Daemons[0].Warning)

	assert.Equal(t, "scheduler", snap.Daemons[1].Name)
	assert.Equal(t, 202, snap.Daemons[1].PID)
	assert.Equal(t, uint64(64*bytesPerMiB), snap.Daemons[1].RSSBytes)
	assert.Equal(t, 3, snap.Daemons[1].ChildProcessCount)

	assert.Equal(t, "stopped-svc", snap.Daemons[2].Name)
	assert.Equal(t, 0, snap.Daemons[2].PID)
	assert.Equal(t, uint64(0), snap.Daemons[2].RSSBytes)

	assert.Equal(t, ResourceWarningRSSBytesThreshold+64*bytesPerMiB, snap.TotalRSSBytes)
	assert.Equal(t, 35, snap.TotalChildProcs)
	assert.Equal(t, 16, snap.TestProcessCount)
	assert.Empty(t, snap.Warnings)
	// Stopped PID 0 should not be inspected.
	assert.ElementsMatch(t, []int{101, 202}, inspector.inspected)
}

func TestCollectResourceSnapshot_EmitsThresholdWarnings(t *testing.T) {
	inspector := &stubProcessInspector{
		metricsByID: map[int]ProcessMetrics{
			501: {
				RSSBytes:          ResourceWarningRSSBytesThreshold + 1,
				CPUPercent:        95.4,
				OpenFDs:           512,
				ChildProcessCount: ResourceWarningChildProcessThreshold + 5,
			},
		},
		testProcs: ResourceWarningTestProcessThreshold + 4,
	}

	statuses := []DaemonStatus{
		{Name: "runaway-worker", PID: 501, ActualState: ActualStateRunning},
	}

	snap, err := CollectResourceSnapshot(context.Background(), statuses, inspector)
	require.NoError(t, err)
	require.Len(t, snap.Daemons, 1)

	assert.Contains(t, snap.Daemons[0].Warning, "high child process count (37 > 32)")
	assert.Contains(t, snap.Daemons[0].Warning, "high RSS memory")
	require.Len(t, snap.Warnings, 2)
	assert.Contains(t, snap.Warnings[0], "daemon runaway-worker (pid 501)")
	assert.Contains(t, snap.Warnings[1], "high host .test process count (20 > 16)")
}

func TestCollectResourceSnapshot_OverflowSafeRSSAndErrors(t *testing.T) {
	inspector := &stubProcessInspector{
		metricsByID: map[int]ProcessMetrics{
			10: {RSSBytes: math.MaxUint64 - 100},
			20: {RSSBytes: 500},
		},
	}
	snap, err := CollectResourceSnapshot(context.Background(), []DaemonStatus{
		{Name: "a", PID: 10, ActualState: ActualStateRunning},
		{Name: "b", PID: 20, ActualState: ActualStateRunning},
	}, inspector)
	require.NoError(t, err)
	assert.Equal(t, uint64(math.MaxUint64), snap.TotalRSSBytes)

	errInspector := &stubProcessInspector{
		inspectErr: map[int]error{10: errors.New("permission denied")},
	}
	_, err = CollectResourceSnapshot(context.Background(), []DaemonStatus{
		{Name: "a", PID: 10, ActualState: ActualStateRunning},
	}, errInspector)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "permission denied")

	testErrInspector := &stubProcessInspector{
		testErr: errors.New("ps unavailable"),
	}
	_, err = CollectResourceSnapshot(context.Background(), nil, testErrInspector)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "ps unavailable")
}

func TestFormatResourceSnapshotTable(t *testing.T) {
	assert.Contains(t, FormatResourceSnapshotTable(nil), "No resource telemetry available")

	snap := &HostResourceSnapshot{
		CollectedAt: time.Date(2026, 12, 5, 3, 30, 0, 0, time.UTC),
		Daemons: []ProcessResourceSample{
			{
				Name:              "scheduler",
				PID:               4242,
				State:             "running",
				RSSBytes:          2 * bytesPerGiB,
				CPUPercent:        45.2,
				OpenFDs:           64,
				ChildProcessCount: 40,
				Warning:           "high child process count (40 > 32); high RSS memory (2.00 GiB > 1.00 GiB)",
			},
			{
				Name:  "ambient",
				PID:   0,
				State: "stopped",
			},
		},
		TotalRSSBytes:    2 * bytesPerGiB,
		TotalChildProcs:  40,
		TestProcessCount: 22,
		Warnings: []string{
			"daemon scheduler (pid 4242): high child process count (40 > 32)",
			"high host .test process count (22 > 16): possible test fork-bomb",
		},
	}

	out := FormatResourceSnapshotTable(snap)
	assert.Contains(t, out, "DAEMON")
	assert.Contains(t, out, "scheduler")
	assert.Contains(t, out, "4242")
	assert.Contains(t, out, "2.00 GiB")
	assert.Contains(t, out, "45.2%")
	assert.Contains(t, out, "ambient")
	assert.Contains(t, out, "total_rss=2.00 GiB")
	assert.Contains(t, out, "total_children=40")
	assert.Contains(t, out, "test_procs=22")
	assert.Contains(t, out, "WARNINGS:")
	assert.Contains(t, out, "possible test fork-bomb")

	tableBytes, err := snap.FormatTable()
	require.NoError(t, err)
	assert.Equal(t, out, string(tableBytes))
}

func TestResourceTelemetryParsers(t *testing.T) {
	rss, cpu, ok := parsePSRSSAndCPU("  20480  3.7 \n")
	require.True(t, ok)
	assert.Equal(t, uint64(20480*1024), rss)
	assert.InDelta(t, 3.7, cpu, 0.001)

	_, _, ok = parsePSRSSAndCPU("")
	assert.False(t, ok)

	_, _, ok = parsePSRSSAndCPU("notanumber 1.0")
	assert.False(t, ok)

	psTree := `
  100   1
  101 100
  102 100
  103 101
  104 103
  200   1
  201 200
  300 300
`
	assert.Equal(t, 4, countDescendantsFromPSTable(psTree, 100))
	assert.Equal(t, 1, countDescendantsFromPSTable(psTree, 200))
	assert.Equal(t, 0, countDescendantsFromPSTable(psTree, 999))
	assert.Equal(t, 0, countDescendantsFromPSTable(psTree, 0))

	lsofOut := "p1234\nfcwd\nn/tmp\nftxt\nn/bin/zqk\nf0\nn/dev/null\nf1\nnpipe\nf2\nnpipe\nf10\nnsocket\n"
	assert.Equal(t, 4, parseLsofFDCount(lsofOut))

	psArgs := `
/sbin/launchd
/var/folders/xx/go-build/overseer.test -test.v
/tmp/scheduler.test -test.run=TestFoo
go test ./...
my-daemon --foreground
/usr/local/bin/zqk daemon run
`
	assert.Equal(t, 2, countTestProcessesFromPSArgs(psArgs))
}

func TestDefaultProcessInspector_GracefulZeroForInvalidPID(t *testing.T) {
	insp := NewDefaultProcessInspector()

	m, err := insp.InspectProcess(context.Background(), 0)
	require.NoError(t, err)
	assert.Equal(t, ProcessMetrics{}, m)

	m, err = insp.InspectProcess(context.Background(), -5)
	require.NoError(t, err)
	assert.Equal(t, ProcessMetrics{}, m)

	// Very high non-existent PID should degrade gracefully without error.
	m, err = insp.InspectProcess(context.Background(), 99999999)
	require.NoError(t, err)
	assert.Equal(t, ProcessMetrics{}, m)
}

func TestCollectResourceSnapshot_ConcurrentSafe(t *testing.T) {
	inspector := &stubProcessInspector{
		metricsByID: map[int]ProcessMetrics{
			777: {RSSBytes: 12 * bytesPerMiB, CPUPercent: 2.5, OpenFDs: 10, ChildProcessCount: 1},
		},
		testProcs: 2,
	}
	statuses := []DaemonStatus{
		{Name: "scheduler", PID: 777, ActualState: ActualStateRunning},
	}

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		goroutinelabels.NewGoroutine("resource_telemetry_test.collect", "concurrent resource snapshot collection test").StartSimple(func() {
			defer wg.Done()
			snap, err := CollectResourceSnapshot(context.Background(), statuses, inspector)
			assert.NoError(t, err)
			assert.NotNil(t, snap)
		})
	}
	wg.Wait()
}

func TestFormatResourceSnapshotTable_PinsLayout(t *testing.T) {
	snap := &HostResourceSnapshot{
		CollectedAt: time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC),
		Daemons: []ProcessResourceSample{
			{Name: "zqk-mcp", PID: 4242, State: "running", RSSBytes: 64 << 20, CPUPercent: 12.345, OpenFDs: 31, ChildProcessCount: 2},
			{Name: "zqk-scheduler-with-long-name", State: "stopped", Warning: "pid file stale"},
		},
		TotalRSSBytes:    64 << 20,
		TotalChildProcs:  2,
		TestProcessCount: 7,
		Warnings:         []string{"high host .test process count"},
	}

	want := strings.Join([]string{
		"DAEMON                        PID   STATE    RSS       CPU%   FDS  CHILDREN  WARNING\n",
		"zqk-mcp                       4242  running  64.0 MiB  12.3%  31   2         -\n",
		"zqk-scheduler-with-long-name  -     stopped  0 B       0.0%   0    0         pid file stale\n",
		"\n",
		"Summary: total_rss=64.0 MiB  total_children=2  test_procs=7  collected_at=2026-12-27T10:00:00Z\n",
		"\n",
		"WARNINGS:\n",
		"  - high host .test process count\n",
	}, "")
	assert.Equal(t, want, FormatResourceSnapshotTable(snap))
}
