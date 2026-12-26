package overseer

import (
	"bytes"
	"context"
	"fmt"
	"math"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/zqk-os/zqk/pkg/logging"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	// ResourceWarningChildProcessThreshold is the per-daemon child process count above which a warning is emitted.
	ResourceWarningChildProcessThreshold = 32
	// ResourceWarningTestProcessThreshold is the host-wide .test process count above which a warning is emitted.
	ResourceWarningTestProcessThreshold = 16
	// ResourceWarningRSSBytesThreshold is the per-daemon RSS threshold (1 GiB) above which a warning is emitted.
	ResourceWarningRSSBytesThreshold uint64 = 1 << 30

	defaultInspectorTimeout = 2 * time.Second
	bytesPerKiB             = 1024
	bytesPerMiB             = 1024 * 1024
	bytesPerGiB             = 1024 * 1024 * 1024
)

// ProcessResourceSample captures live resource usage for a single managed daemon.
type ProcessResourceSample struct {
	Name              string  `json:"name" yaml:"name"`
	PID               int     `json:"pid" yaml:"pid"`
	State             string  `json:"state" yaml:"state"`
	RSSBytes          uint64  `json:"rss_bytes" yaml:"rss_bytes"`
	CPUPercent        float64 `json:"cpu_percent" yaml:"cpu_percent"`
	OpenFDs           int     `json:"open_fds" yaml:"open_fds"`
	ChildProcessCount int     `json:"child_process_count" yaml:"child_process_count"`
	Warning           string  `json:"warning,omitempty" yaml:"warning,omitempty"`
}

// HostResourceSnapshot aggregates live daemon and host resource telemetry.
type HostResourceSnapshot struct {
	CollectedAt      time.Time               `json:"collected_at" yaml:"collected_at"`
	Daemons          []ProcessResourceSample `json:"daemons" yaml:"daemons"`
	TotalRSSBytes    uint64                  `json:"total_rss_bytes" yaml:"total_rss_bytes"`
	TotalChildProcs  int                     `json:"total_child_procs" yaml:"total_child_procs"`
	TestProcessCount int                     `json:"test_process_count" yaml:"test_process_count"`
	Warnings         []string                `json:"warnings,omitempty" yaml:"warnings,omitempty"`
}

// FormatTable implements printer.TablePrintable for seamless CLI table formatting.
func (s *HostResourceSnapshot) FormatTable() ([]byte, error) {
	return []byte(FormatResourceSnapshotTable(s)), nil
}

// ProcessMetrics holds raw OS-level metrics for a single PID.
type ProcessMetrics struct {
	RSSBytes          uint64
	CPUPercent        float64
	OpenFDs           int
	ChildProcessCount int
}

// ProcessInspector abstracts live OS process inspection for deterministic testing.
type ProcessInspector interface {
	InspectProcess(ctx context.Context, pid int) (ProcessMetrics, error)
	CountTestProcesses(ctx context.Context) (int, error)
}

// DefaultProcessInspector collects live process metrics on Unix/macOS hosts
// using bounded exec.CommandContext calls with graceful degradation for exited PIDs.
type DefaultProcessInspector struct {
	Timeout time.Duration
}

// NewDefaultProcessInspector returns a DefaultProcessInspector with a 2-second command timeout.
func NewDefaultProcessInspector() *DefaultProcessInspector {
	return &DefaultProcessInspector{Timeout: defaultInspectorTimeout}
}

func (d *DefaultProcessInspector) timeout() time.Duration {
	if d != nil && d.Timeout > 0 {
		return d.Timeout
	}
	return defaultInspectorTimeout
}

func (d *DefaultProcessInspector) withTimeout(ctx context.Context) (context.Context, context.CancelFunc) {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithTimeout(ctx, d.timeout())
}

// InspectProcess returns live RSS, CPU%, open FD count, and descendant child process count for pid.
// Exited or missing PIDs gracefully return zero metrics with a nil error.
func (d *DefaultProcessInspector) InspectProcess(ctx context.Context, pid int) (ProcessMetrics, error) {
	if pid <= 0 {
		return ProcessMetrics{}, nil
	}

	psCtx, cancel := d.withTimeout(ctx)
	defer cancel()

	// #nosec G204 -- fixed ps invocation with integer PID
	out, err := exec.CommandContext(psCtx, "ps", "-o", "rss=,%cpu=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		// Process likely exited or is inaccessible; degrade gracefully.
		return ProcessMetrics{}, nil
	}

	rssBytes, cpuPct, ok := parsePSRSSAndCPU(string(out))
	if !ok {
		return ProcessMetrics{}, nil
	}

	metrics := ProcessMetrics{
		RSSBytes:   rssBytes,
		CPUPercent: cpuPct,
	}

	// Count descendant child processes (non-fatal on error).
	if childCount, err := d.countDescendantProcesses(ctx, pid); err == nil {
		metrics.ChildProcessCount = childCount
	}

	// Count open file descriptors (non-fatal on error).
	if fdCount, err := d.countOpenFDs(ctx, pid); err == nil {
		metrics.OpenFDs = fdCount
	}

	return metrics, nil
}

func (d *DefaultProcessInspector) countDescendantProcesses(ctx context.Context, rootPID int) (int, error) {
	psCtx, cancel := context.WithTimeout(ctx, d.timeout())
	defer cancel()

	out, err := exec.CommandContext(psCtx, "ps", "-eo", "pid=,ppid=").Output()
	if err != nil {
		return 0, err
	}
	return countDescendantsFromPSTable(string(out), rootPID), nil
}

func (d *DefaultProcessInspector) countOpenFDs(ctx context.Context, pid int) (int, error) {
	if runtime.GOOS == "linux" {
		entries, err := fileutil.ReadDir(fmt.Sprintf("/proc/%d/fd", pid))
		if err == nil {
			return len(entries), nil
		}
	}

	lsofCtx, cancel := context.WithTimeout(ctx, d.timeout())
	defer cancel()

	// #nosec G204 -- fixed lsof invocation with integer PID
	out, err := exec.CommandContext(lsofCtx, "lsof", "-p", strconv.Itoa(pid), "-Fn").Output()
	if err != nil {
		return 0, nil
	}
	return parseLsofFDCount(string(out)), nil
}

// CountTestProcesses returns the number of running *.test processes on the host.
func (d *DefaultProcessInspector) CountTestProcesses(ctx context.Context) (int, error) {
	psCtx, cancel := d.withTimeout(ctx)
	defer cancel()

	out, err := exec.CommandContext(psCtx, "ps", "-eo", "args=").Output()
	if err != nil {
		return 0, nil
	}
	return countTestProcessesFromPSArgs(string(out)), nil
}

// CollectResourceSnapshot gathers live resource telemetry for all provided daemon statuses
// and host-wide .test process counts, emitting warnings when thresholds are exceeded.
func CollectResourceSnapshot(ctx context.Context, statuses []DaemonStatus, inspector ProcessInspector) (*HostResourceSnapshot, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if inspector == nil {
		inspector = NewDefaultProcessInspector()
	}

	snap := &HostResourceSnapshot{
		CollectedAt: time.Now().UTC(),
		Daemons:     make([]ProcessResourceSample, 0, len(statuses)),
	}

	sortedStatuses := make([]DaemonStatus, len(statuses))
	copy(sortedStatuses, statuses)
	sort.Slice(sortedStatuses, func(i, j int) bool {
		return sortedStatuses[i].Name < sortedStatuses[j].Name
	})

	for _, st := range sortedStatuses {
		sample := ProcessResourceSample{
			Name:  st.Name,
			PID:   st.PID,
			State: string(st.ActualState),
		}

		if st.PID > 0 {
			metrics, err := inspector.InspectProcess(ctx, st.PID)
			if err != nil {
				return nil, fmt.Errorf("inspect daemon %s (pid %d): %w", st.Name, st.PID, err)
			}
			sample.RSSBytes = metrics.RSSBytes
			sample.CPUPercent = metrics.CPUPercent
			sample.OpenFDs = metrics.OpenFDs
			sample.ChildProcessCount = metrics.ChildProcessCount
		}

		var daemonWarnings []string
		if sample.ChildProcessCount > ResourceWarningChildProcessThreshold {
			daemonWarnings = append(daemonWarnings, fmt.Sprintf(
				"high child process count (%d > %d)",
				sample.ChildProcessCount,
				ResourceWarningChildProcessThreshold,
			))
		}
		if sample.RSSBytes > ResourceWarningRSSBytesThreshold {
			daemonWarnings = append(daemonWarnings, fmt.Sprintf(
				"high RSS memory (%s > %s)",
				formatResourceBytes(sample.RSSBytes),
				formatResourceBytes(ResourceWarningRSSBytesThreshold),
			))
		}
		if len(daemonWarnings) > 0 {
			sample.Warning = strings.Join(daemonWarnings, "; ")
			snap.Warnings = append(snap.Warnings, fmt.Sprintf("daemon %s (pid %d): %s", sample.Name, sample.PID, sample.Warning))
		}

		// Overflow-safe RSS accumulation.
		if sample.RSSBytes > math.MaxUint64-snap.TotalRSSBytes {
			snap.TotalRSSBytes = math.MaxUint64
		} else {
			snap.TotalRSSBytes += sample.RSSBytes
		}
		snap.TotalChildProcs += sample.ChildProcessCount
		snap.Daemons = append(snap.Daemons, sample)
	}

	testCount, err := inspector.CountTestProcesses(ctx)
	if err != nil {
		return nil, fmt.Errorf("count host test processes: %w", err)
	}
	snap.TestProcessCount = testCount
	if snap.TestProcessCount > ResourceWarningTestProcessThreshold {
		snap.Warnings = append(snap.Warnings, fmt.Sprintf(
			"high host .test process count (%d > %d): possible test fork-bomb",
			snap.TestProcessCount,
			ResourceWarningTestProcessThreshold,
		))
	}

	return snap, nil
}

// FormatResourceSnapshotTable renders a HostResourceSnapshot as a clean human-readable table.
func FormatResourceSnapshotTable(snap *HostResourceSnapshot) string {
	if snap == nil {
		return "No resource telemetry available.\n"
	}

	var buf bytes.Buffer
	tw := tabwriter.NewWriter(&buf, 0, 4, 2, ' ', 0)
	if _, err := fmt.Fprintln(tw, "DAEMON\tPID\tSTATE\tRSS\tCPU%\tFDS\tCHILDREN\tWARNING"); err != nil {
		logging.LogSwallowedError(err)
	}
	for _, d := range snap.Daemons {
		pidStr := "-"
		if d.PID > 0 {
			pidStr = strconv.Itoa(d.PID)
		}
		warnStr := d.Warning
		if warnStr == "" {
			warnStr = "-"
		}
		if _, err := fmt.Fprintf(
			tw,
			"%s\t%s\t%s\t%s\t%.1f%%\t%d\t%d\t%s\n",
			d.Name,
			pidStr,
			d.State,
			formatResourceBytes(d.RSSBytes),
			d.CPUPercent,
			d.OpenFDs,
			d.ChildProcessCount,
			warnStr,
		); err != nil {
			logging.LogSwallowedError(err)
		}
	}
	if err := tw.Flush(); err != nil {
		logging.LogSwallowedError(err)
	}

	if _, err := fmt.Fprintf(
		&buf,
		"\nSummary: total_rss=%s  total_children=%d  test_procs=%d  collected_at=%s\n",
		formatResourceBytes(snap.TotalRSSBytes),
		snap.TotalChildProcs,
		snap.TestProcessCount,
		snap.CollectedAt.UTC().Format(time.RFC3339),
	); err != nil {
		logging.LogSwallowedError(err)
	}

	if len(snap.Warnings) > 0 {
		if _, err := fmt.Fprintln(&buf, "\nWARNINGS:"); err != nil {
			logging.LogSwallowedError(err)
		}
		for _, w := range snap.Warnings {
			if _, err := fmt.Fprintf(&buf, "  - %s\n", w); err != nil {
				logging.LogSwallowedError(err)
			}
		}
	}

	return buf.String()
}

func formatResourceBytes(b uint64) string {
	switch {
	case b >= bytesPerGiB:
		return fmt.Sprintf("%.2f GiB", float64(b)/float64(bytesPerGiB))
	case b >= bytesPerMiB:
		return fmt.Sprintf("%.1f MiB", float64(b)/float64(bytesPerMiB))
	case b >= bytesPerKiB:
		return fmt.Sprintf("%.1f KiB", float64(b)/float64(bytesPerKiB))
	default:
		return fmt.Sprintf("%d B", b)
	}
}

func parsePSRSSAndCPU(raw string) (uint64, float64, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return 0, 0, false
	}
	lines := strings.Split(trimmed, "\n")
	fields := strings.Fields(lines[0])
	if len(fields) < 2 {
		return 0, 0, false
	}
	rssKB, err := strconv.ParseUint(fields[0], 10, 64)
	if err != nil {
		return 0, 0, false
	}
	cpuPct, err := strconv.ParseFloat(fields[1], 64)
	if err != nil || math.IsNaN(cpuPct) || math.IsInf(cpuPct, 0) {
		cpuPct = 0
	}
	var rssBytes uint64
	if rssKB > math.MaxUint64/bytesPerKiB {
		rssBytes = math.MaxUint64
	} else {
		rssBytes = rssKB * bytesPerKiB
	}
	return rssBytes, cpuPct, true
}

func countDescendantsFromPSTable(raw string, rootPID int) int {
	if rootPID <= 0 {
		return 0
	}
	children := make(map[int][]int)
	for _, line := range strings.Split(raw, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		pid, err1 := strconv.Atoi(fields[0])
		ppid, err2 := strconv.Atoi(fields[1])
		if err1 != nil || err2 != nil || pid <= 0 || pid == ppid {
			continue
		}
		children[ppid] = append(children[ppid], pid)
	}

	visited := map[int]bool{rootPID: true}
	queue := append([]int(nil), children[rootPID]...)
	count := 0
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		if visited[cur] {
			continue
		}
		visited[cur] = true
		count++
		queue = append(queue, children[cur]...)
	}
	return count
}

func parseLsofFDCount(raw string) int {
	count := 0
	for _, line := range strings.Split(raw, "\n") {
		if len(line) < 2 || line[0] != 'f' {
			continue
		}
		if line[1] >= '0' && line[1] <= '9' {
			count++
		}
	}
	return count
}

func countTestProcessesFromPSArgs(raw string) int {
	count := 0
	for _, line := range strings.Split(raw, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		base := filepath.Base(fields[0])
		if strings.HasSuffix(base, ".test") {
			count++
		}
	}
	return count
}
