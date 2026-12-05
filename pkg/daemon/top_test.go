package daemon

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParsePSOutput(t *testing.T) {
	raw := `  PID  PPID %CPU    RSS COMM
  100     1  0.5  20480 /usr/local/bin/zqk
  101   100  2.4  51200 /usr/local/bin/zqk
  102   101 12.75 10240 /var/folders/xx/b001/daemon.test
  103     1  0.0   4096 /Applications/My App/helper
  bad   100  1.0   1024 invalid-pid
  104   bad  1.0   1024 invalid-ppid
  105     1  NaN   2048 nan-cpu
`

	samples := ParsePSOutput(raw)
	require.Len(t, samples, 5)

	assert.Equal(t, ProcessSample{
		PID: 100, PPID: 1, CPUPercent: 0.5, RSSKiB: 20480, Command: "/usr/local/bin/zqk",
	}, samples[0])
	assert.Equal(t, ProcessSample{
		PID: 101, PPID: 100, CPUPercent: 2.4, RSSKiB: 51200, Command: "/usr/local/bin/zqk",
	}, samples[1])
	assert.Equal(t, ProcessSample{
		PID: 102, PPID: 101, CPUPercent: 12.75, RSSKiB: 10240, Command: "/var/folders/xx/b001/daemon.test",
	}, samples[2])
	assert.Equal(t, "/Applications/My App/helper", samples[3].Command)
	assert.Equal(t, float64(0), samples[4].CPUPercent)
}

func TestIsTestBinaryCommand(t *testing.T) {
	assert.True(t, IsTestBinaryCommand("daemon.test"))
	assert.True(t, IsTestBinaryCommand("/var/folders/ab/cd/T/go-build123/b001/overseer.test"))
	assert.False(t, IsTestBinaryCommand(".test"))
	assert.False(t, IsTestBinaryCommand("/usr/local/bin/zqk"))
	assert.False(t, IsTestBinaryCommand("test"))
	assert.False(t, IsTestBinaryCommand(""))
}

func TestClassifyPressureLevel(t *testing.T) {
	assert.Equal(t, PressureLevelOK, ClassifyPressureLevel(0, DefaultWarnTestProcs))
	assert.Equal(t, PressureLevelOK, ClassifyPressureLevel(7, DefaultWarnTestProcs))
	assert.Equal(t, PressureLevelElevated, ClassifyPressureLevel(8, DefaultWarnTestProcs))
	assert.Equal(t, PressureLevelElevated, ClassifyPressureLevel(19, DefaultWarnTestProcs))
	assert.Equal(t, PressureLevelCritical, ClassifyPressureLevel(20, DefaultWarnTestProcs))
	assert.Equal(t, PressureLevelCritical, ClassifyPressureLevel(42, DefaultWarnTestProcs))

	// Custom lower warn threshold
	assert.Equal(t, PressureLevelOK, ClassifyPressureLevel(2, 3))
	assert.Equal(t, PressureLevelElevated, ClassifyPressureLevel(3, 3))
	assert.Equal(t, PressureLevelCritical, ClassifyPressureLevel(20, 3))

	// Custom higher warn threshold scales critical threshold
	assert.Equal(t, PressureLevelOK, ClassifyPressureLevel(24, 25))
	assert.Equal(t, PressureLevelElevated, ClassifyPressureLevel(25, 25))
	assert.Equal(t, PressureLevelCritical, ClassifyPressureLevel(50, 25))

	// Zero/negative warn threshold falls back to default (8)
	assert.Equal(t, PressureLevelElevated, ClassifyPressureLevel(8, 0))
	assert.Equal(t, PressureLevelOK, ClassifyPressureLevel(7, -5))
}

func TestParseLsofFDCount(t *testing.T) {
	raw := `COMMAND   PID USER   FD   TYPE DEVICE SIZE/OFF NODE NAME
zqk     12345 user  cwd    DIR    1,5      512    2 /workspace
zqk     12345 user  txt    REG    1,5 12345678  100 /usr/local/bin/zqk
zqk     12345 user    0r   CHR    3,2      0t0  309 /dev/null
zqk     12345 user    1w   REG    1,5     1024  400 /tmp/out.log
`
	assert.Equal(t, 4, ParseLsofFDCount(raw))
	assert.Equal(t, 0, ParseLsofFDCount(""))
}

func TestCollectTopReport_TreeCountingAndTestPressure(t *testing.T) {
	fixedTime := time.Date(2026, 12, 5, 3, 30, 0, 0, time.UTC)

	samples := []ProcessSample{
		{PID: 1000, PPID: 1, CPUPercent: 0.4, RSSKiB: 20480, Command: "/bin/zqk"},
		{PID: 1010, PPID: 1000, CPUPercent: 1.5, RSSKiB: 40960, Command: "/bin/zqk"},
		{PID: 1011, PPID: 1010, CPUPercent: 0.2, RSSKiB: 10240, Command: "/bin/worker"},
		{PID: 1012, PPID: 1011, CPUPercent: 0.1, RSSKiB: 5120, Command: "/bin/subworker"},
		{PID: 1020, PPID: 1000, CPUPercent: 3.25, RSSKiB: 102400, Command: "/bin/zqk"},
		// 8 stray .test processes -> elevated
		{PID: 2001, PPID: 1, CPUPercent: 10.0, RSSKiB: 10240, Command: "/tmp/a.test"},
		{PID: 2002, PPID: 1, CPUPercent: 10.0, RSSKiB: 10240, Command: "/tmp/b.test"},
		{PID: 2003, PPID: 1, CPUPercent: 10.0, RSSKiB: 10240, Command: "/tmp/c.test"},
		{PID: 2004, PPID: 1, CPUPercent: 10.0, RSSKiB: 10240, Command: "/tmp/d.test"},
		{PID: 2005, PPID: 1, CPUPercent: 10.0, RSSKiB: 10240, Command: "/tmp/e.test"},
		{PID: 2006, PPID: 1, CPUPercent: 10.0, RSSKiB: 10240, Command: "/tmp/f.test"},
		{PID: 2007, PPID: 1, CPUPercent: 10.0, RSSKiB: 10240, Command: "/tmp/g.test"},
		{PID: 2008, PPID: 1, CPUPercent: 10.0, RSSKiB: 10240, Command: "/tmp/h.test"},
	}

	fdMap := map[int]int{
		1000: 14,
		1010: 28,
		1020: -1, // simulate unavailable FD count
	}

	targets := []DaemonTarget{
		{Name: "overseer", PID: 1000, State: "running", Supervised: true},
		{Name: "scheduler", PID: 1010, State: "running", Supervised: true},
		{Name: "ambient", PID: 1020, State: "running", Supervised: true, StaleBinary: true},
		{Name: "steward", PID: 0, State: "stopped", Supervised: false},
	}

	report, err := CollectTopReport(context.Background(), targets, TopOptions{
		OverseerRunning: true,
		OverseerPID:     1000,
		WarnTestProcs:   8,
		Sampler: func(ctx context.Context) ([]ProcessSample, error) {
			return samples, nil
		},
		FDCounter: func(ctx context.Context, pid int) int {
			return fdMap[pid]
		},
		Now: func() time.Time { return fixedTime },
	})
	require.NoError(t, err)
	require.NotNil(t, report)

	assert.True(t, report.OverseerRunning)
	assert.Equal(t, 1000, report.OverseerPID)
	assert.Equal(t, fixedTime, report.SampledAt)
	require.Len(t, report.Daemons, 4)

	// Overseer has descendants 1010, 1011, 1012, 1020
	assert.Equal(t, []int{1010, 1011, 1012, 1020}, report.Daemons[0].ChildPIDs)
	assert.Equal(t, 20.0, report.Daemons[0].RSSMB)
	assert.Equal(t, 14, report.Daemons[0].OpenFDs)

	// Scheduler has child 1011 and grandchild 1012
	assert.Equal(t, []int{1011, 1012}, report.Daemons[1].ChildPIDs)
	assert.Equal(t, 40.0, report.Daemons[1].RSSMB)
	assert.Equal(t, 28, report.Daemons[1].OpenFDs)

	// Ambient has stale binary and unavailable FDs (-1)
	assert.True(t, report.Daemons[2].StaleBinary)
	assert.Equal(t, -1, report.Daemons[2].OpenFDs)
	assert.Equal(t, 100.0, report.Daemons[2].RSSMB)
	assert.Empty(t, report.Daemons[2].ChildPIDs)

	// Steward is stopped
	assert.Equal(t, 0, report.Daemons[3].PID)
	assert.Equal(t, 0.0, report.Daemons[3].RSSMB)
	assert.Equal(t, 0, report.Daemons[3].OpenFDs)
	assert.Empty(t, report.Daemons[3].ChildPIDs)

	// Totals
	assert.Equal(t, 3, report.Totals.RunningDaemons)
	assert.Equal(t, 5.15, report.Totals.TotalCPUPercent)
	assert.Equal(t, 160.0, report.Totals.TotalRSSMB)
	assert.Equal(t, 42, report.Totals.TotalOpenFDs) // ignores -1
	assert.Equal(t, 6, report.Totals.TotalChildPIDs)
	assert.Equal(t, 1, report.Totals.StaleBinaryCount)

	// Test pressure
	assert.Equal(t, 8, report.TestPressure.TestProcessCount)
	assert.Equal(t, 80.0, report.TestPressure.TestProcessRSSMB)
	assert.Equal(t, PressureLevelElevated, report.TestPressure.PressureLevel)
}

func TestCollectDescendantPIDs_CycleGuard(t *testing.T) {
	children := map[int][]int{
		10: {20},
		20: {30},
		30: {10, 20},
	}
	got := collectDescendantPIDs(10, children)
	assert.Equal(t, []int{20, 30}, got)
}
