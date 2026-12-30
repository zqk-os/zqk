package scheduler

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	// DefaultHeartbeatHistoryFileName stores append-only scheduler keep-alive timestamps.
	DefaultHeartbeatHistoryFileName = "heartbeat_history.jsonl"
	// DefaultHeartbeatGapWindow is the default lookback window for gap reporting (14 days).
	DefaultHeartbeatGapWindow = 14 * 24 * time.Hour
	// DefaultHeartbeatGapThreshold is the default gap duration threshold (1 hour).
	DefaultHeartbeatGapThreshold = time.Hour
)

var heartbeatHistoryMu sync.Mutex

type heartbeatHistoryEntry struct {
	TS  string `json:"ts"`
	PID int    `json:"pid,omitempty"`
}

// HeartbeatGapOptions configures read-only heartbeat gap analysis.
type HeartbeatGapOptions struct {
	Window time.Duration
	MinGap time.Duration
	Now    time.Time
}

// HeartbeatGap describes a single interval where no scheduler heartbeat was recorded
// for longer than the configured threshold.
type HeartbeatGap struct {
	Start           string `json:"start" yaml:"start"`
	End             string `json:"end" yaml:"end"`
	Duration        string `json:"duration" yaml:"duration"`
	DurationSeconds int64  `json:"duration_seconds" yaml:"duration_seconds"`
}

// HeartbeatGapReport summarizes scheduler heartbeat continuity over a lookback window.
type HeartbeatGapReport struct {
	ProjectRoot         string         `json:"project_root" yaml:"project_root"`
	HistoryFile         string         `json:"history_file" yaml:"history_file"`
	Exists              bool           `json:"exists" yaml:"exists"`
	Window              string         `json:"window" yaml:"window"`
	MinGap              string         `json:"min_gap" yaml:"min_gap"`
	SamplesCount        int            `json:"samples_count" yaml:"samples_count"`
	MalformedLines      int            `json:"malformed_lines" yaml:"malformed_lines"`
	GapCount            int            `json:"gap_count" yaml:"gap_count"`
	MaxGap              string         `json:"max_gap" yaml:"max_gap"`
	MaxGapSeconds       int64          `json:"max_gap_seconds" yaml:"max_gap_seconds"`
	HasGapOverThreshold bool           `json:"has_gap_over_threshold" yaml:"has_gap_over_threshold"`
	Gaps                []HeartbeatGap `json:"gaps" yaml:"gaps"`
}

// GetHeartbeatHistoryFilePath returns the path to .zqk/scheduler/heartbeat_history.jsonl.
func GetHeartbeatHistoryFilePath(projectRoot string) string {
	return filepath.Join(projectRoot, paths.ProjectDataDir, paths.SchedulerDir, DefaultHeartbeatHistoryFileName)
}

func appendHeartbeatHistory(projectRoot string, ts time.Time) error {
	if projectRoot == emptyValue {
		return nil
	}
	historyPath := GetHeartbeatHistoryFilePath(projectRoot)
	schedulerDir := filepath.Dir(historyPath)
	if err := fileutil.MkdirAll(schedulerDir, paths.DirPerm755); err != nil {
		return errfmt.Newf("failed to create scheduler directory").Wrap(err)
	}
	line, err := json.Marshal(heartbeatHistoryEntry{
		TS:  ts.UTC().Format(time.RFC3339),
		PID: os.Getpid(),
	})
	if err != nil {
		return err
	}
	line = append(line, '\n')

	heartbeatHistoryMu.Lock()
	defer heartbeatHistoryMu.Unlock()

	f, err := os.OpenFile(historyPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, paths.FilePerm644) //nolint:gosec // G304: path is derived from projectRoot + constant
	if err != nil {
		return err
	}
	defer func() {
		logging.LogSwallowedError(f.Close())
	}()
	_, err = f.Write(line)
	return err
}

// AnalyzeHeartbeatGaps inspects heartbeat_history.jsonl in read-only mode and reports
// any intervals longer than MinGap within Window.
func AnalyzeHeartbeatGaps(projectRoot string, opts HeartbeatGapOptions) (*HeartbeatGapReport, error) {
	if projectRoot == emptyValue {
		return nil, errfmt.Errorf("project root is required")
	}
	window := opts.Window
	if window <= 0 {
		window = DefaultHeartbeatGapWindow
	}
	minGap := opts.MinGap
	if minGap <= 0 {
		minGap = DefaultHeartbeatGapThreshold
	}
	now := opts.Now
	if now.IsZero() {
		now = time.Now().UTC()
	} else {
		now = now.UTC()
	}
	windowStart := now.Add(-window)

	historyPath := GetHeartbeatHistoryFilePath(projectRoot)
	report := &HeartbeatGapReport{
		ProjectRoot: projectRoot,
		HistoryFile: historyPath,
		Window:      window.String(),
		MinGap:      minGap.String(),
		MaxGap:      "0s",
		Gaps:        []HeartbeatGap{},
	}

	f, err := os.Open(historyPath) //nolint:gosec // G304: path is derived from projectRoot + constant
	if err != nil {
		if fileutil.IsNotExist(err) {
			return report, nil
		}
		return nil, errfmt.Newf("failed to open heartbeat history").Wrap(err)
	}
	defer func() {
		logging.LogSwallowedError(f.Close())
	}()
	report.Exists = true

	var samples []time.Time
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := scanner.Bytes()
		if len(line) == 0 {
			continue
		}
		var entry heartbeatHistoryEntry
		if err := json.Unmarshal(line, &entry); err != nil {
			report.MalformedLines++
			continue
		}
		ts, err := time.Parse(time.RFC3339Nano, entry.TS)
		if err != nil {
			ts, err = time.Parse(time.RFC3339, entry.TS)
			if err != nil {
				report.MalformedLines++
				continue
			}
		}
		ts = ts.UTC()
		if ts.Before(windowStart) || ts.After(now) {
			continue
		}
		samples = append(samples, ts)
	}
	if err := scanner.Err(); err != nil {
		return nil, errfmt.Newf("failed to scan heartbeat history").Wrap(err)
	}

	report.SamplesCount = len(samples)
	if len(samples) == 0 {
		return report, nil
	}

	sort.Slice(samples, func(i, j int) bool {
		return samples[i].Before(samples[j])
	})

	var maxGapDur time.Duration
	recordInterval := func(start, end time.Time) {
		dur := end.Sub(start)
		if dur > maxGapDur {
			maxGapDur = dur
		}
		if dur > minGap {
			report.Gaps = append(report.Gaps, HeartbeatGap{
				Start:           start.UTC().Format(time.RFC3339),
				End:             end.UTC().Format(time.RFC3339),
				Duration:        dur.Round(time.Second).String(),
				DurationSeconds: int64(dur.Seconds()),
			})
		}
	}

	for i := 1; i < len(samples); i++ {
		recordInterval(samples[i-1], samples[i])
	}
	// Also check trailing silence from the last recorded heartbeat to now.
	if now.After(samples[len(samples)-1]) {
		recordInterval(samples[len(samples)-1], now)
	}

	report.GapCount = len(report.Gaps)
	report.MaxGap = maxGapDur.Round(time.Second).String()
	report.MaxGapSeconds = int64(maxGapDur.Seconds())
	report.HasGapOverThreshold = report.GapCount > 0
	return report, nil
}
