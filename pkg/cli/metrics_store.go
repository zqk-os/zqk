package cli

import (
	"bufio"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// DefaultCommandMetricsRetentionDays is the default retention period for day-rolled chunk files.
const DefaultCommandMetricsRetentionDays = 14

// FileMetricsStore implements MetricsStore using a JSON file with an append-only
// JSONL delta log, bounded automatic compaction, day-rolling, and timeseries chunk integration.
type FileMetricsStore struct {
	filePath            string
	chunksDir           string
	retentionDays       int
	windowDate          string       // UTC date formatted as YYYY-MM-DD for current in-memory / active file
	metrics             atomic.Value // holds map[string]*CommandMetrics
	mu                  sync.Mutex
	flusherWg           sync.WaitGroup
	deltaMaxRecords     int   // optional override; <= 0 uses defaultDeltaCompactionMaxRecords
	deltaMaxBytes       int64 // optional override; <= 0 uses defaultDeltaCompactionMaxBytes
	pendingDeltaRecords int   // in-process delta count hint; guarded by mu
}

func cloneCommandMetrics(v *CommandMetrics) *CommandMetrics {
	if v == nil {
		return nil
	}
	vCopy := *v
	if len(v.ExitCodes) > 0 {
		vCopy.ExitCodes = maps.Clone(v.ExitCodes)
	} else {
		vCopy.ExitCodes = nil
	}
	if len(v.ErrorClasses) > 0 {
		vCopy.ErrorClasses = maps.Clone(v.ErrorClasses)
	} else {
		vCopy.ErrorClasses = nil
	}
	return &vCopy
}

// cloneCommandMetricsMap returns a deep copy of the map values (struct and nested map copies); empty input yields a new empty map.
func cloneCommandMetricsMap(src map[string]*CommandMetrics) map[string]*CommandMetrics {
	if len(src) == 0 {
		return make(map[string]*CommandMetrics)
	}
	out := make(map[string]*CommandMetrics, len(src))
	for k, v := range src {
		if v == nil {
			continue
		}
		out[k] = cloneCommandMetrics(v)
	}
	return out
}

func (s *FileMetricsStore) loadMetricsMap() map[string]*CommandMetrics {
	if s == nil {
		return make(map[string]*CommandMetrics)
	}
	if loaded := s.metrics.Load(); loaded != nil {
		if m, ok := loaded.(map[string]*CommandMetrics); ok && m != nil {
			return m
		}
	}
	return make(map[string]*CommandMetrics)
}

func parseCompactMetricsDate(dateStr string) (string, error) {
	trimmed := strings.TrimSpace(dateStr)
	var t time.Time
	var err error
	switch len(trimmed) {
	case 10:
		t, err = time.Parse("2006-01-02", trimmed)
	case 8:
		t, err = time.Parse("20060102", trimmed)
	default:
		return "", errfmt.Errorf("invalid metrics date %q: expected YYYY-MM-DD or YYYYMMDD", dateStr)
	}
	if err != nil {
		return "", errfmt.Errorf("invalid metrics date %q: %w", dateStr, err)
	}
	return t.Format("20060102"), nil
}

// NewFileMetricsStore creates a new file-based metrics store using default chunks directory and retention
func NewFileMetricsStore(filePath string) (*FileMetricsStore, error) {
	chunksDir := filepath.Join(filepath.Dir(filePath), paths.MetricsCommandMetricsSubdir)
	return NewFileMetricsStoreWithConfig(filePath, chunksDir, DefaultCommandMetricsRetentionDays)
}

// NewFileMetricsStoreWithConfig creates a new file-based metrics store with custom chunks directory and retention
func NewFileMetricsStoreWithConfig(filePath, chunksDir string, retentionDays int) (*FileMetricsStore, error) {
	if retentionDays <= 0 {
		retentionDays = DefaultCommandMetricsRetentionDays
	}
	store := &FileMetricsStore{
		filePath:      filePath,
		chunksDir:     chunksDir,
		retentionDays: retentionDays,
	}
	store.metrics.Store(make(map[string]*CommandMetrics))

	// Load existing metrics
	if err := fileutil.IgnoreNotExist(store.Load()); err != nil {
		return nil, errfmt.Newf("failed to load metrics").Wrap(err)
	}

	return store, nil
}

// WindowDate returns the current active window date (YYYY-MM-DD).
func (s *FileMetricsStore) WindowDate() string {
	if s == nil {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.windowDate
}

// Load loads metrics from the aggregate snapshot and replays any uncompacted delta
// log records, automatically performing day-rolling if the date has changed.
func (s *FileMetricsStore) Load() error {
	if err := s.validateStorePath(); err != nil {
		return err
	}
	today := time.Now().UTC().Format("2006-01-02")

	if !fileutil.Exists(s.filePath) && !fileutil.Exists(s.deltaLogPath()) {
		s.setInMemoryState(make(map[string]*CommandMetrics), today, 0)
		return nil
	}

	return s.withMetricsFileLock(func() error {
		state, err := s.loadStateFromDiskUnlocked(today)
		if err != nil {
			return err
		}

		pendingDeltas := state.deltaCount
		if state.rolled {
			if saveErr := s.saveMetrics(state.metrics, state.windowDate); saveErr != nil {
				logging.LogSwallowedError(saveErr)
			}
			if clearErr := s.clearDeltaLog(); clearErr != nil {
				logging.LogSwallowedError(clearErr)
			}
			if pruneErr := s.pruneChunks(); pruneErr != nil {
				logging.LogSwallowedError(pruneErr)
			}
			pendingDeltas = 0
		}

		s.setInMemoryState(cloneCommandMetricsMap(state.metrics), state.windowDate, pendingDeltas)
		return nil
	})
}

// Save compacts any pending delta records and saves the aggregate metrics snapshot to disk.
func (s *FileMetricsStore) Save() error {
	return s.withMetricsFileLock(func() error {
		metricsCopy, windowDate := s.snapshotInMemoryState()
		if fileutil.Exists(s.deltaLogPath()) {
			refDate := windowDate
			if refDate == "" {
				refDate = time.Now().UTC().Format("2006-01-02")
			}
			return s.compactUnlocked(refDate)
		}
		return s.saveMetrics(metricsCopy, windowDate)
	})
}

// saveMetrics saves metrics to file without holding the lock
func (s *FileMetricsStore) saveMetrics(metrics map[string]*CommandMetrics, windowDate string) error {
	// Ensure directory exists
	dir := filepath.Dir(s.filePath)
	if err := fileutil.MkdirAll(dir, paths.DirPerm755); err != nil {
		return errfmt.Newf("failed to create metrics directory").Wrap(err)
	}

	if windowDate == "" {
		windowDate = time.Now().UTC().Format("2006-01-02")
	}

	fileData := struct {
		Metrics    map[string]*CommandMetrics `json:"metrics"`
		Updated    time.Time                  `json:"updated"`
		WindowDate string                     `json:"window_date"`
	}{
		Metrics:    metrics,
		Updated:    time.Now().UTC(),
		WindowDate: windowDate,
	}

	data, err := json.MarshalIndent(fileData, "", "  ")
	if err != nil {
		return errfmt.Newf("failed to marshal metrics").Wrap(err)
	}

	if err := fileutil.WriteFileAtomic(s.filePath, data, paths.FilePerm600); err != nil {
		return errfmt.Newf("failed to write metrics file").Wrap(err)
	}

	return nil
}

// RollDay compacts pending deltas, rolls the current metrics under the given dateStr
// into chunks, clears the delta log, and resets for the current day.
func (s *FileMetricsStore) RollDay(dateStr string) error {
	return s.withMetricsFileLock(func() error {
		inMemMetrics, inMemWindow := s.snapshotInMemoryState()
		today := time.Now().UTC().Format("2006-01-02")
		refDate := inMemWindow
		if refDate == "" {
			refDate = today
		}

		current := inMemMetrics
		if fileutil.Exists(s.filePath) || fileutil.Exists(s.deltaLogPath()) {
			state, loadErr := s.loadStateFromDiskUnlocked(refDate)
			if loadErr != nil {
				return loadErr
			}
			if len(state.metrics) > 0 {
				current = state.metrics
			}
		}

		if len(current) > 0 {
			targetDate := dateStr
			if targetDate == "" {
				targetDate = refDate
			}
			if err := s.archiveRolledMetrics(current, targetDate); err != nil {
				return err
			}
		}

		emptyMap := make(map[string]*CommandMetrics)
		if saveErr := s.saveMetrics(emptyMap, today); saveErr != nil {
			logging.LogSwallowedError(saveErr)
		}
		if clearErr := s.clearDeltaLog(); clearErr != nil {
			logging.LogSwallowedError(clearErr)
		}
		if pruneErr := s.pruneChunks(); pruneErr != nil {
			logging.LogSwallowedError(pruneErr)
		}

		s.setInMemoryState(emptyMap, today, 0)
		return nil
	})
}

// archiveRolledMetrics writes a day's aggregated metrics to chunksDir and appends timeseries points.
func (s *FileMetricsStore) archiveRolledMetrics(metrics map[string]*CommandMetrics, dateStr string) error {
	if len(metrics) == 0 || s.chunksDir == "" {
		return nil
	}
	compactDate, err := parseCompactMetricsDate(dateStr)
	if err != nil {
		return err
	}
	if err := fileutil.MkdirAll(s.chunksDir, paths.DirPerm755); err != nil {
		return errfmt.Newf("failed to create chunks directory").Wrap(err)
	}

	chunkFileName := fmt.Sprintf("command_metrics_%s.json", compactDate)
	chunkFilePath := filepath.Join(s.chunksDir, chunkFileName)

	fileData := struct {
		Metrics    map[string]*CommandMetrics `json:"metrics"`
		Updated    time.Time                  `json:"updated"`
		WindowDate string                     `json:"window_date"`
	}{
		Metrics:    metrics,
		Updated:    time.Now().UTC(),
		WindowDate: dateStr,
	}

	data, err := json.MarshalIndent(fileData, "", "  ")
	if err != nil {
		return errfmt.Newf("failed to marshal rolled metrics").Wrap(err)
	}

	if err := fileutil.WriteFileAtomic(chunkFilePath, data, paths.FilePerm600); err != nil {
		return errfmt.Newf("failed to write rolled chunk file").Wrap(err)
	}

	// Write base+delta timeseries points matching timeseries architecture
	s.writeTimeseriesPoints(metrics, dateStr)
	return nil
}

func appendTimeSeriesPoint(dir, series string, pTime time.Time, value int64) {
	if err := writeTimeSeriesPoint(dir, series, pTime, value); err != nil {
		logging.LogSwallowedError(err)
	}
}

// writeTimeseriesPoints appends timeseries samples for command metrics into .chunk files.
func (s *FileMetricsStore) writeTimeseriesPoints(m map[string]*CommandMetrics, dateStr string) {
	if s.chunksDir == "" || len(m) == 0 {
		return
	}
	t, err := time.Parse("2006-01-02", dateStr)
	if err != nil {
		t = time.Now().UTC()
	}

	var totalInvocations, totalFailures, totalTimeouts int64
	for cmdName, cmdM := range m {
		if cmdM == nil {
			continue
		}
		totalInvocations += int64(cmdM.InvocationCount)
		totalFailures += int64(cmdM.FailureCount)
		totalTimeouts += int64(cmdM.TimeoutCount)

		series := fmt.Sprintf("cmd_%s", sanitizeSeriesName(cmdName))
		appendTimeSeriesPoint(s.chunksDir, series, t, int64(cmdM.InvocationCount))
	}

	appendTimeSeriesPoint(s.chunksDir, "total_invocations", t, totalInvocations)
	appendTimeSeriesPoint(s.chunksDir, "total_failures", t, totalFailures)
	appendTimeSeriesPoint(s.chunksDir, "total_timeouts", t, totalTimeouts)
}

// writeTimeSeriesPoint writes a binary delta-encoded sample to .chunk file matching timeseries architecture.
func writeTimeSeriesPoint(dir, series string, pTime time.Time, value int64) error {
	if dir == "" || series == "" {
		return nil
	}
	if err := fileutil.MkdirAll(dir, paths.DirPerm755); err != nil {
		return err
	}

	chunkDur := 24 * time.Hour
	start := pTime.UTC().Truncate(chunkDur)
	baseUnix := start.Unix()

	chunkName := fmt.Sprintf("%s_%s.chunk", sanitizeSeriesName(series), start.Format("20060102T1504"))
	chunkPath := filepath.Join(dir, chunkName)

	f, err := fileutil.OpenFile(chunkPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, paths.FilePerm600)
	if err != nil {
		return err
	}
	defer f.Close()

	w := bufio.NewWriter(f)

	dt := pTime.Unix() - baseUnix
	if dt < 0 {
		dt = 0
	}
	var buf [binary.MaxVarintLen64]byte
	n := binary.PutVarint(buf[:], dt)
	if _, err := w.Write(buf[:n]); err != nil {
		return err
	}

	// ZigZag encode value
	u := uint64(value) //nolint:gosec // G115: conversion preserves the intended bit pattern or the value is bounded by its source
	ux := (u << 1) ^ (u >> 63)
	n = binary.PutUvarint(buf[:], ux)
	if _, err := w.Write(buf[:n]); err != nil {
		return err
	}

	return w.Flush()
}

func sanitizeSeriesName(s string) string {
	res := make([]rune, 0, len(s))
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			res = append(res, r)
		} else {
			res = append(res, '_')
		}
	}
	return string(res)
}

// pruneChunks removes day-rolled json chunks and .chunk files older than retentionDays.
func (s *FileMetricsStore) pruneChunks() error {
	if s.retentionDays <= 0 || s.chunksDir == "" {
		return nil
	}
	cutoff := time.Now().UTC().Add(-time.Duration(s.retentionDays) * 24 * time.Hour)
	entries, err := fileutil.ReadDir(s.chunksDir)
	if err != nil {
		if fileutil.IsNotExist(err) {
			return nil
		}
		return err
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		ext := filepath.Ext(name)
		if ext != ".chunk" && !strings.HasPrefix(name, "command_metrics_") {
			continue
		}
		path := filepath.Join(s.chunksDir, name)
		info, err := fileutil.Stat(path)
		if err != nil {
			continue
		}
		if info.ModTime().Before(cutoff) {
			if rmErr := fileutil.Remove(path); rmErr != nil {
				logging.LogSwallowedError(rmErr)
			}
		}
	}
	return nil
}

// PruneOldChunks explicitly triggers chunk pruning.
func (s *FileMetricsStore) PruneOldChunks() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.pruneChunks()
}

// RecordCommandExecution records a command execution metric by appending a compact
// redacted JSONL delta record under the cross-process file lock, rolling the day if
// the UTC date changed, and compacting into the aggregate snapshot only when bounded
// compaction thresholds are reached.
func (s *FileMetricsStore) RecordCommandExecution(metric *CommandMetric) error {
	if err := s.validateStorePath(); err != nil {
		return err
	}
	if metric == nil {
		return errfmt.Errorf("command metric is nil")
	}

	return s.withMetricsFileLock(func() error {
		s.flusherWg.Add(1)
		defer s.flusherWg.Done()

		delta := newCommandMetricDelta(metric)
		deltaDay := delta.Timestamp.UTC().Format("2006-01-02")
		currentWindow := s.WindowDate()

		if currentWindow != "" && currentWindow != deltaDay {
			return s.recordWithDayRolloverUnlocked(delta, deltaDay)
		}

		deltaSize, err := s.appendDeltaRecord(delta)
		if err != nil {
			return err
		}

		if !s.applyDeltaInMemory(delta, deltaDay, deltaSize) {
			return nil
		}
		return s.compactUnlocked(deltaDay)
	})
}

// WaitForFlushes waits for any in-flight background flushes to complete.
func (s *FileMetricsStore) WaitForFlushes() {
	if s == nil {
		return
	}
	s.flusherWg.Wait()
}

// GetCommandMetrics gets metrics for a specific command from the current active window.
func (s *FileMetricsStore) GetCommandMetrics(command string) (*CommandMetrics, error) {
	c := s.loadMetricsMap()
	metrics, exists := c[command]
	if !exists || metrics == nil {
		return nil, nil
	}

	// Return a deep copy
	return cloneCommandMetrics(metrics), nil
}

// GetAllMetrics gets all command metrics for the current active window (today).
func (s *FileMetricsStore) GetAllMetrics() (map[string]*CommandMetrics, error) {
	c := s.loadMetricsMap()
	return cloneCommandMetricsMap(c), nil
}

// GetMetricsForDate gets command metrics for a specific date (YYYY-MM-DD or YYYYMMDD).
func (s *FileMetricsStore) GetMetricsForDate(dateStr string) (map[string]*CommandMetrics, error) {
	if s == nil {
		return make(map[string]*CommandMetrics), nil
	}
	normalizedDate, err := parseCompactMetricsDate(dateStr)
	if err != nil {
		return nil, err
	}
	todayCompact := strings.ReplaceAll(s.WindowDate(), "-", "")

	if normalizedDate == todayCompact {
		return s.GetAllMetrics()
	}

	if s.chunksDir == "" {
		return make(map[string]*CommandMetrics), nil
	}

	chunkFile := filepath.Join(s.chunksDir, fmt.Sprintf("command_metrics_%s.json", normalizedDate))
	data, err := fileutil.ReadFile(chunkFile)
	if err != nil {
		if fileutil.IsNotExist(err) {
			return make(map[string]*CommandMetrics), nil
		}
		return nil, errfmt.Newf("failed to read rolled metrics for %s", dateStr).Wrap(err)
	}

	var fileData struct {
		Metrics map[string]*CommandMetrics `json:"metrics"`
	}
	if err := json.Unmarshal(data, &fileData); err != nil {
		return nil, errfmt.Newf("failed to parse rolled metrics for %s", dateStr).Wrap(err)
	}
	if fileData.Metrics == nil {
		return make(map[string]*CommandMetrics), nil
	}
	return cloneCommandMetricsMap(fileData.Metrics), nil
}

func (s *FileMetricsStore) aggregateMetricsWithCutoff(cutoffDateStr string) (map[string]*CommandMetrics, error) {
	result := cloneCommandMetricsMap(s.loadMetricsMap())
	if s == nil || s.chunksDir == "" {
		return result, nil
	}

	entries, err := fileutil.ReadDir(s.chunksDir)
	if err != nil {
		if fileutil.IsNotExist(err) {
			return result, nil
		}
		return nil, err
	}

	for _, e := range entries {
		if e.IsDir() || !strings.HasPrefix(e.Name(), "command_metrics_") || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		if cutoffDateStr != "" {
			datePart := strings.TrimSuffix(strings.TrimPrefix(e.Name(), "command_metrics_"), ".json")
			if datePart < cutoffDateStr {
				continue
			}
		}
		chunkPath := filepath.Join(s.chunksDir, e.Name())
		data, err := fileutil.ReadFile(chunkPath)
		if err != nil {
			continue
		}
		var fileData struct {
			Metrics map[string]*CommandMetrics `json:"metrics"`
		}
		if err := json.Unmarshal(data, &fileData); err != nil || fileData.Metrics == nil {
			continue
		}
		mergeCommandMetrics(result, fileData.Metrics)
	}

	return result, nil
}

// GetAllTimeMetrics aggregates metrics across all historical day-rolled chunks and the current window.
func (s *FileMetricsStore) GetAllTimeMetrics() (map[string]*CommandMetrics, error) {
	return s.aggregateMetricsWithCutoff("")
}

// GetMetricsSince aggregates command metrics from the past duration d up to now.
func (s *FileMetricsStore) GetMetricsSince(d time.Duration) (map[string]*CommandMetrics, error) {
	cutoffDateStr := time.Now().UTC().Add(-d).Format("20060102")
	return s.aggregateMetricsWithCutoff(cutoffDateStr)
}

// ListRolledDates returns a sorted list of dates (YYYY-MM-DD) for which day-rolled chunks exist.
func (s *FileMetricsStore) ListRolledDates() ([]string, error) {
	if s.chunksDir == "" {
		return nil, nil
	}
	entries, err := fileutil.ReadDir(s.chunksDir)
	if err != nil {
		if fileutil.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}

	var dates []string
	for _, e := range entries {
		if e.IsDir() || !strings.HasPrefix(e.Name(), "command_metrics_") || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		datePart := strings.TrimSuffix(strings.TrimPrefix(e.Name(), "command_metrics_"), ".json")
		if t, err := time.Parse("20060102", datePart); err == nil {
			dates = append(dates, t.Format("2006-01-02"))
		}
	}
	sort.Strings(dates)
	return dates, nil
}

// mergeCommandMetrics merges src metrics into dst map.
func mergeCommandMetrics(dst, src map[string]*CommandMetrics) {
	for k, v := range src {
		if v == nil {
			continue
		}
		existing, ok := dst[k]
		if !ok || existing == nil {
			dst[k] = cloneCommandMetrics(v)
			continue
		}

		oldCount := existing.InvocationCount
		newCount := oldCount + v.InvocationCount
		existing.InvocationCount = newCount
		existing.SuccessCount += v.SuccessCount
		existing.AdvisoryCount += v.AdvisoryCount
		existing.FailureCount += v.FailureCount
		existing.TimeoutCount += v.TimeoutCount
		existing.ExitCodes = mergeStringIntCounts(existing.ExitCodes, v.ExitCodes)
		existing.ErrorClasses = mergeStringIntCounts(existing.ErrorClasses, v.ErrorClasses)

		if v.FastestDuration > 0 && (v.FastestDuration < existing.FastestDuration || existing.FastestDuration == 0) {
			existing.FastestDuration = v.FastestDuration
		}
		if v.SlowestDuration > existing.SlowestDuration {
			existing.SlowestDuration = v.SlowestDuration
		}

		if newCount > 0 {
			combinedDuration := int64(existing.AvgDuration)*int64(oldCount) + int64(v.AvgDuration)*int64(v.InvocationCount)
			existing.AvgDuration = time.Duration(combinedDuration / int64(newCount))
			existing.BaselineDuration = existing.AvgDuration

			existing.ErrorRate = float64(existing.FailureCount) / float64(newCount) * 100
			existing.TimeoutRate = float64(existing.TimeoutCount) / float64(newCount) * 100
		}

		if v.MaxMemoryBytes > existing.MaxMemoryBytes {
			existing.MaxMemoryBytes = v.MaxMemoryBytes
		}
		if newCount > 0 && (existing.AvgMemoryBytes > 0 || v.AvgMemoryBytes > 0) {
			combinedMem := existing.AvgMemoryBytes*uint64(oldCount) + v.AvgMemoryBytes*uint64(v.InvocationCount) //nolint:gosec // G115: conversion preserves the intended bit pattern or the value is bounded by its source
			existing.AvgMemoryBytes = combinedMem / uint64(newCount)
		}

		if !v.FirstSeen.IsZero() && (existing.FirstSeen.IsZero() || v.FirstSeen.Before(existing.FirstSeen)) {
			existing.FirstSeen = v.FirstSeen
		}
		if v.LastSeen.After(existing.LastSeen) {
			existing.LastSeen = v.LastSeen
		}
	}
}

func mergeStringIntCounts(dst, src map[string]int) map[string]int {
	if len(src) == 0 {
		return dst
	}
	if dst == nil {
		dst = make(map[string]int, len(src))
	}
	for k, count := range src {
		dst[k] += count
	}
	return dst
}
