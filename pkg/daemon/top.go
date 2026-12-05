package daemon

import (
	"bufio"
	"bytes"
	"context"
	"math"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/errfmt"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	// DefaultWarnTestProcs is the default active .test process count threshold for "elevated" pressure.
	DefaultWarnTestProcs = 8
	// DefaultCriticalTestProcs is the default active .test process count threshold for "critical" pressure.
	DefaultCriticalTestProcs = 20

	// PressureLevelOK indicates normal host .test process activity.
	PressureLevelOK = "ok"
	// PressureLevelElevated indicates elevated host .test process pressure.
	PressureLevelElevated = "elevated"
	// PressureLevelCritical indicates critical host .test process pressure.
	PressureLevelCritical = "critical"

	defaultCommandTimeout = 3 * time.Second
)

// ProcessSample represents a single OS process snapshot row.
type ProcessSample struct {
	PID        int
	PPID       int
	CPUPercent float64
	RSSKiB     int64
	Command    string
}

// ProcessSampler collects a snapshot of host processes.
type ProcessSampler func(ctx context.Context) ([]ProcessSample, error)

// FDCounter counts open file descriptors for a given PID.
// Returns -1 when the file descriptor count cannot be determined.
type FDCounter func(ctx context.Context, pid int) int

// DaemonTarget describes a daemon whose live resource telemetry should be sampled.
type DaemonTarget struct {
	Name        string
	PID         int
	State       string
	Supervised  bool
	StaleBinary bool
}

// DaemonTelemetry holds live resource telemetry for a single daemon process.
type DaemonTelemetry struct {
	Name        string  `json:"name" yaml:"name"`
	PID         int     `json:"pid" yaml:"pid"`
	State       string  `json:"state" yaml:"state"`
	Supervised  bool    `json:"supervised" yaml:"supervised"`
	CPUPercent  float64 `json:"cpu_percent" yaml:"cpu_percent"`
	RSSMB       float64 `json:"rss_mb" yaml:"rss_mb"`
	OpenFDs     int     `json:"open_fds" yaml:"open_fds"`
	ChildPIDs   []int   `json:"child_pids" yaml:"child_pids"`
	StaleBinary bool    `json:"stale_binary" yaml:"stale_binary"`
}

// ResourceTotals aggregates resource consumption across sampled daemons.
type ResourceTotals struct {
	RunningDaemons   int     `json:"running_daemons" yaml:"running_daemons"`
	TotalCPUPercent  float64 `json:"total_cpu_percent" yaml:"total_cpu_percent"`
	TotalRSSMB       float64 `json:"total_rss_mb" yaml:"total_rss_mb"`
	TotalOpenFDs     int     `json:"total_open_fds" yaml:"total_open_fds"`
	TotalChildPIDs   int     `json:"total_child_pids" yaml:"total_child_pids"`
	StaleBinaryCount int     `json:"stale_binary_count" yaml:"stale_binary_count"`
}

// TestPressureSummary captures host-wide Go .test process pressure.
type TestPressureSummary struct {
	TestProcessCount  int     `json:"test_process_count" yaml:"test_process_count"`
	TestProcessRSSMB  float64 `json:"test_process_rss_mb" yaml:"test_process_rss_mb"`
	PressureLevel     string  `json:"pressure_level" yaml:"pressure_level"`
	WarnThreshold     int     `json:"warn_threshold" yaml:"warn_threshold"`
	CriticalThreshold int     `json:"critical_threshold" yaml:"critical_threshold"`
}

// TopReport is the complete resource telemetry snapshot emitted by daemon top.
type TopReport struct {
	OverseerRunning bool                `json:"overseer_running" yaml:"overseer_running"`
	OverseerPID     int                 `json:"overseer_pid,omitempty" yaml:"overseer_pid,omitempty"`
	Daemons         []DaemonTelemetry   `json:"daemons" yaml:"daemons"`
	Totals          ResourceTotals      `json:"totals" yaml:"totals"`
	TestPressure    TestPressureSummary `json:"test_pressure" yaml:"test_pressure"`
	SampledAt       time.Time           `json:"sampled_at" yaml:"sampled_at"`
}

// TopOptions controls sampling behavior for CollectTopReport.
type TopOptions struct {
	OverseerRunning bool
	OverseerPID     int
	WarnTestProcs   int
	Sampler         ProcessSampler
	FDCounter       FDCounter
	Now             func() time.Time
}

// CollectTopReport samples host processes and builds a TopReport for targets.
func CollectTopReport(ctx context.Context, targets []DaemonTarget, opts TopOptions) (*TopReport, error) {
	sampler := opts.Sampler
	if sampler == nil {
		sampler = DefaultProcessSampler
	}
	fdCounter := opts.FDCounter
	if fdCounter == nil {
		fdCounter = DefaultFDCounter
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}

	samples, err := sampler(ctx)
	if err != nil {
		return nil, errfmt.Newf("sample host processes").Wrap(err)
	}

	byPID := make(map[int]ProcessSample, len(samples))
	childrenByPPID := make(map[int][]int, len(samples))
	for _, s := range samples {
		if s.PID <= 0 {
			continue
		}
		byPID[s.PID] = s
		if s.PPID > 0 && s.PPID != s.PID {
			childrenByPPID[s.PPID] = append(childrenByPPID[s.PPID], s.PID)
		}
	}

	daemons := make([]DaemonTelemetry, 0, len(targets))
	var totals ResourceTotals

	for _, target := range targets {
		entry := DaemonTelemetry{
			Name:        target.Name,
			PID:         target.PID,
			State:       target.State,
			Supervised:  target.Supervised,
			ChildPIDs:   []int{},
			StaleBinary: target.StaleBinary,
		}

		if target.StaleBinary {
			totals.StaleBinaryCount++
		}

		if target.PID > 0 {
			if proc, ok := byPID[target.PID]; ok {
				entry.CPUPercent = round2(proc.CPUPercent)
				entry.RSSMB = round2(kibToMB(proc.RSSKiB))
				entry.ChildPIDs = collectDescendantPIDs(target.PID, childrenByPPID)
				entry.OpenFDs = fdCounter(ctx, target.PID)

				totals.RunningDaemons++
				totals.TotalCPUPercent = round2(totals.TotalCPUPercent + entry.CPUPercent)
				totals.TotalRSSMB = round2(totals.TotalRSSMB + entry.RSSMB)
				totals.TotalChildPIDs += len(entry.ChildPIDs)
				if entry.OpenFDs > 0 {
					totals.TotalOpenFDs += entry.OpenFDs
				}
			}
		}

		daemons = append(daemons, entry)
	}

	pressure := SummarizeTestPressure(samples, opts.WarnTestProcs)

	return &TopReport{
		OverseerRunning: opts.OverseerRunning,
		OverseerPID:     opts.OverseerPID,
		Daemons:         daemons,
		Totals:          totals,
		TestPressure:    pressure,
		SampledAt:       nowFn().UTC(),
	}, nil
}

// ParsePSOutput parses portable `ps -axo pid,ppid,pcpu,rss,comm` output into ProcessSample rows.
func ParsePSOutput(raw string) []ProcessSample {
	var samples []ProcessSample
	scanner := bufio.NewScanner(strings.NewReader(raw))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 5 {
			continue
		}
		pid, err := strconv.Atoi(fields[0])
		if err != nil || pid <= 0 {
			// Skip header row (e.g. "PID PPID %CPU RSS COMM") or invalid lines.
			continue
		}
		ppid, err := strconv.Atoi(fields[1])
		if err != nil || ppid < 0 {
			continue
		}
		cpu, err := strconv.ParseFloat(fields[2], 64)
		if err != nil || math.IsNaN(cpu) || math.IsInf(cpu, 0) || cpu < 0 {
			cpu = 0
		}
		rss, err := strconv.ParseInt(fields[3], 10, 64)
		if err != nil || rss < 0 {
			rss = 0
		}
		cmd := strings.Join(fields[4:], " ")
		samples = append(samples, ProcessSample{
			PID:        pid,
			PPID:       ppid,
			CPUPercent: cpu,
			RSSKiB:     rss,
			Command:    cmd,
		})
	}
	return samples
}

// IsTestBinaryCommand reports whether a ps comm/command string represents a Go `.test` binary.
func IsTestBinaryCommand(command string) bool {
	trimmed := strings.TrimSpace(command)
	if trimmed == "" {
		return false
	}
	base := filepath.Base(trimmed)
	return strings.HasSuffix(base, ".test") && len(base) > len(".test")
}

// ResolvePressureThresholds returns normalized (warn, critical) thresholds.
func ResolvePressureThresholds(warnThreshold int) (int, int) {
	warn := warnThreshold
	if warn <= 0 {
		warn = DefaultWarnTestProcs
	}
	critical := DefaultCriticalTestProcs
	if warn >= critical {
		critical = warn * 2
	}
	return warn, critical
}

// ClassifyPressureLevel classifies a `.test` process count into ok, elevated, or critical.
func ClassifyPressureLevel(count, warnThreshold int) string {
	warn, critical := ResolvePressureThresholds(warnThreshold)
	switch {
	case count >= critical:
		return PressureLevelCritical
	case count >= warn:
		return PressureLevelElevated
	default:
		return PressureLevelOK
	}
}

// SummarizeTestPressure computes host-wide `.test` process count, total RSS MB, and pressure level.
func SummarizeTestPressure(samples []ProcessSample, warnThreshold int) TestPressureSummary {
	warn, critical := ResolvePressureThresholds(warnThreshold)
	var count int
	var totalRSSKiB int64
	for _, s := range samples {
		if IsTestBinaryCommand(s.Command) {
			count++
			if s.RSSKiB > 0 {
				totalRSSKiB += s.RSSKiB
			}
		}
	}
	return TestPressureSummary{
		TestProcessCount:  count,
		TestProcessRSSMB:  round2(kibToMB(totalRSSKiB)),
		PressureLevel:     ClassifyPressureLevel(count, warn),
		WarnThreshold:     warn,
		CriticalThreshold: critical,
	}
}

// DefaultProcessSampler executes portable `ps -axo pid,ppid,pcpu,rss,comm`.
func DefaultProcessSampler(ctx context.Context) ([]ProcessSample, error) {
	runCtx, cancel := context.WithTimeout(ctx, defaultCommandTimeout)
	defer cancel()

	cmd := exec.CommandContext(runCtx, "ps", "-axo", "pid,ppid,pcpu,rss,comm")
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	if err := cmd.Run(); err != nil {
		return nil, errfmt.Newf("execute ps").Wrap(err)
	}
	return ParsePSOutput(stdout.String()), nil
}

// DefaultFDCounter counts open file descriptors for pid via /proc/<pid>/fd or `lsof`.
// Returns -1 gracefully if neither mechanism is available or permitted.
func DefaultFDCounter(ctx context.Context, pid int) int {
	if pid <= 0 {
		return 0
	}

	// Fast path on Linux: /proc/<pid>/fd
	procFDDir := filepath.Join("/proc", strconv.Itoa(pid), "fd")
	if entries, err := fileutil.ReadDir(procFDDir); err == nil {
		return len(entries)
	}

	// Portable fallback on macOS/BSD: lsof -n -P -p <pid>
	runCtx, cancel := context.WithTimeout(ctx, defaultCommandTimeout)
	defer cancel()

	cmd := exec.CommandContext(runCtx, "lsof", "-n", "-P", "-p", strconv.Itoa(pid))
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	if err := cmd.Run(); err != nil {
		return -1
	}
	return ParseLsofFDCount(stdout.String())
}

// ParseLsofFDCount counts open file descriptor rows in `lsof -n -P -p <pid>` output.
func ParseLsofFDCount(raw string) int {
	scanner := bufio.NewScanner(strings.NewReader(raw))
	count := 0
	headerSeen := false
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		if !headerSeen && strings.HasPrefix(line, "COMMAND") {
			headerSeen = true
			continue
		}
		count++
	}
	return count
}

func collectDescendantPIDs(rootPID int, childrenByPPID map[int][]int) []int {
	visited := map[int]bool{rootPID: true}
	queue := append([]int(nil), childrenByPPID[rootPID]...)
	var descendants []int

	for len(queue) > 0 {
		curr := queue[0]
		queue = queue[1:]
		if curr <= 0 || visited[curr] {
			continue
		}
		visited[curr] = true
		descendants = append(descendants, curr)
		queue = append(queue, childrenByPPID[curr]...)
	}

	if len(descendants) == 0 {
		return []int{}
	}
	sort.Ints(descendants)
	return descendants
}

func kibToMB(kib int64) float64 {
	if kib <= 0 {
		return 0
	}
	return float64(kib) / 1024.0
}

func round2(v float64) float64 {
	return math.Round(v*100) / 100
}
