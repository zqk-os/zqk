package cli

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"hash/fnv"
	"io"
	"maps"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	filelock "github.com/zqk-os/zqk/pkg/storage/file"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	// defaultDeltaCompactionMaxRecords triggers automatic compaction once the delta log
	// reaches this many appended records.
	defaultDeltaCompactionMaxRecords = 64

	// defaultDeltaCompactionMaxBytes triggers automatic compaction once the delta log
	// file reaches this size in bytes (64 KiB).
	defaultDeltaCompactionMaxBytes int64 = 64 * 1024

	// deltaLogSuffix is appended to the aggregate metrics file path to form the sibling
	// append-only JSONL delta log path (e.g., command_metrics.json.deltas.jsonl).
	deltaLogSuffix = ".deltas.jsonl"

	// maxCommandMetricSeries caps active normalized command keys before folding overflow
	// into overflowCommandMetricSeries.
	maxCommandMetricSeries = 256

	// overflowCommandMetricSeries is the bucket used once maxCommandMetricSeries is reached.
	overflowCommandMetricSeries = "<other>"

	// metricsFileLockTimeout bounds cross-process lock acquisition for metrics operations.
	metricsFileLockTimeout = 10 * time.Second

	// metricsPathStripeCount bounds in-process path serialization locks without unbounded maps.
	metricsPathStripeCount = 64
)

var metricsPathStripes [metricsPathStripeCount]sync.Mutex

type metricsLockGuard struct {
	handle       filelock.LockHandle
	unlockInProc func()
}

func lockMetricsPathInProcess(filePath string) func() {
	h := fnv.New32a()
	if _, err := h.Write([]byte(filepath.Clean(filePath))); err != nil {
		logging.LogSwallowedError(err)
	}
	mu := &metricsPathStripes[h.Sum32()%metricsPathStripeCount]
	mu.Lock()
	return mu.Unlock
}

// commandMetricDelta is the compact, redacted JSONL record appended per command execution.
type commandMetricDelta struct {
	Command        string        `json:"c"`
	NormalizedCmd  string        `json:"n"`
	Duration       time.Duration `json:"d"`
	Success        bool          `json:"s,omitempty"`
	Advisory       bool          `json:"adv,omitempty"`
	ExitCode       int           `json:"ec,omitempty"`
	ErrorClass     string        `json:"err_cls,omitempty"`
	TimedOut       bool          `json:"to,omitempty"`
	Timestamp      time.Time     `json:"t"`
	MaxMemoryBytes uint64        `json:"m,omitempty"`
}

type loadedMetricsState struct {
	metrics      map[string]*CommandMetrics
	windowDate   string
	deltaCount   int
	hasDeltaFile bool
	rolled       bool
}

func newCommandMetricDelta(metric *CommandMetric) commandMetricDelta {
	ts := metric.Timestamp.UTC()
	if ts.IsZero() {
		ts = time.Now().UTC()
	}
	advisory := metric.Advisory || IsAdvisoryExit(nil, metric.ExitCode, metric.TimedOut)
	errorClass := strings.TrimSpace(metric.ErrorClass)
	if errorClass == "" && (!metric.Success || metric.ExitCode != 0 || metric.TimedOut || advisory) {
		switch {
		case metric.TimedOut || metric.ExitCode == 124:
			errorClass = ErrorClassTimeout
		case advisory:
			errorClass = ErrorClassAdvisoryWarning
		default:
			errorClass = ClassifyCommandError(nil, metric.ExitCode, metric.TimedOut)
			if errorClass == ErrorClassCommandError && strings.Contains(strings.ToLower(metric.Error), "not found") {
				errorClass = ErrorClassNotFound
			}
		}
	}
	return commandMetricDelta{
		Command:        RedactSecrets(metric.Command),
		NormalizedCmd:  RedactSecrets(metric.NormalizedCmd),
		Duration:       metric.Duration,
		Success:        metric.Success,
		Advisory:       advisory,
		ExitCode:       metric.ExitCode,
		ErrorClass:     errorClass,
		TimedOut:       metric.TimedOut,
		Timestamp:      ts,
		MaxMemoryBytes: metric.MaxMemoryBytes,
	}
}

// MetricsDeltaLogPath returns the sibling append-only JSONL delta log path
// associated with a command metrics baseline file path.
func MetricsDeltaLogPath(filePath string) string {
	if strings.TrimSpace(filePath) == "" {
		return ""
	}
	return filePath + deltaLogSuffix
}

// MetricsStoreHasPersistedData reports whether either the aggregate metrics
// snapshot file or its sibling append-only delta log exists on disk.
func MetricsStoreHasPersistedData(filePath string) bool {
	if strings.TrimSpace(filePath) == "" {
		return false
	}
	if _, err := fileutil.Lstat(filePath); err == nil {
		return true
	}
	if _, err := fileutil.Lstat(MetricsDeltaLogPath(filePath)); err == nil {
		return true
	}
	return false
}

func (s *FileMetricsStore) deltaLogPath() string {
	return MetricsDeltaLogPath(s.filePath)
}

func (s *FileMetricsStore) compactionThresholds() (int, int64) {
	maxRecords := s.deltaMaxRecords
	if maxRecords <= 0 {
		maxRecords = defaultDeltaCompactionMaxRecords
	}
	maxBytes := s.deltaMaxBytes
	if maxBytes <= 0 {
		maxBytes = defaultDeltaCompactionMaxBytes
	}
	return maxRecords, maxBytes
}

func (s *FileMetricsStore) acquireMetricsFileLock() (*metricsLockGuard, error) {
	unlockInProc := lockMetricsPathInProcess(s.filePath)
	if err := fileutil.MkdirAll(filepath.Dir(s.filePath), paths.DirPerm755); err != nil {
		unlockInProc()
		return nil, errfmt.Newf("failed to create metrics directory").Wrap(err)
	}
	handle, err := filelock.NewAutoCleanupStrategy().AcquireLock(s.filePath+".lock", metricsFileLockTimeout)
	if err != nil {
		unlockInProc()
		return nil, errfmt.Newf("failed to lock command metrics").Wrap(err)
	}
	return &metricsLockGuard{handle: handle, unlockInProc: unlockInProc}, nil
}

func releaseMetricsFileLock(guard *metricsLockGuard) {
	if guard == nil {
		return
	}
	if guard.handle != nil {
		if releaseErr := guard.handle.Release(); releaseErr != nil {
			logging.LogSwallowedError(releaseErr)
		}
	}
	if guard.unlockInProc != nil {
		guard.unlockInProc()
	}
}

func (s *FileMetricsStore) validateStorePath() error {
	if s == nil {
		return errfmt.Errorf("metrics store is nil")
	}
	if strings.TrimSpace(s.filePath) == "" {
		return errfmt.Errorf("metrics store file path is empty")
	}
	return nil
}

func (s *FileMetricsStore) withMetricsFileLock(fn func() error) error {
	if err := s.validateStorePath(); err != nil {
		return err
	}
	guard, err := s.acquireMetricsFileLock()
	if err != nil {
		return err
	}
	defer releaseMetricsFileLock(guard)
	return fn()
}

func (s *FileMetricsStore) snapshotInMemoryState() (map[string]*CommandMetrics, string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return cloneCommandMetricsMap(s.loadMetricsMap()), s.windowDate
}

func (s *FileMetricsStore) setInMemoryState(metrics map[string]*CommandMetrics, windowDate string, pendingDeltas int) {
	s.mu.Lock()
	s.metrics.Store(metrics)
	s.windowDate = windowDate
	s.pendingDeltaRecords = pendingDeltas
	s.mu.Unlock()
}

func (s *FileMetricsStore) appendDeltaRecord(delta commandMetricDelta) (int64, error) {
	line, err := json.Marshal(delta)
	if err != nil {
		return 0, errfmt.Newf("failed to marshal metrics delta").Wrap(err)
	}
	line = append(line, '\n')

	deltaPath := s.deltaLogPath()
	f, err := fileutil.OpenFile(deltaPath, fileutil.O_CREATE|fileutil.O_WRONLY|fileutil.O_APPEND, paths.FilePerm600)
	if err != nil {
		return 0, errfmt.Newf("failed to open metrics delta log").Wrap(err)
	}
	closed := false
	defer func() {
		if !closed {
			if closeErr := f.Close(); closeErr != nil {
				logging.LogSwallowedError(closeErr)
			}
		}
	}()

	if _, err := f.Write(line); err != nil {
		return 0, errfmt.Newf("failed to append metrics delta").Wrap(err)
	}

	var fileSize int64
	if info, statErr := f.Stat(); statErr == nil {
		fileSize = info.Size()
		if info.Mode().Perm() != paths.FilePerm600 {
			if chmodErr := f.Chmod(paths.FilePerm600); chmodErr != nil {
				logging.LogSwallowedError(chmodErr)
			}
		}
	} else {
		logging.LogSwallowedError(statErr)
	}

	closed = true
	if err := f.Close(); err != nil {
		return 0, errfmt.Newf("failed to close metrics delta log").Wrap(err)
	}
	return fileSize, nil
}

func (s *FileMetricsStore) clearDeltaLog() error {
	if err := fileutil.IgnoreNotExist(fileutil.Remove(s.deltaLogPath())); err != nil {
		return errfmt.Newf("failed to clear metrics delta log").Wrap(err)
	}
	return nil
}

func isEmptyDelta(d commandMetricDelta) bool {
	return d.Command == "" &&
		d.NormalizedCmd == "" &&
		d.Duration == 0 &&
		d.Timestamp.IsZero() &&
		!d.Success &&
		!d.Advisory &&
		d.ExitCode == 0 &&
		d.ErrorClass == "" &&
		!d.TimedOut &&
		d.MaxMemoryBytes == 0
}

func deltaDayUTC(ts time.Time, fallbackDate string) string {
	if ts.IsZero() {
		return fallbackDate
	}
	return ts.UTC().Format("2006-01-02")
}

func resolveSeriesKey(metrics map[string]*CommandMetrics, normalizedKey, safeCommand string) (string, string) {
	if _, known := metrics[normalizedKey]; !known && normalizedKey != overflowCommandMetricSeries && len(metrics) >= maxCommandMetricSeries-1 {
		return overflowCommandMetricSeries, overflowCommandMetricSeries
	}
	return normalizedKey, safeCommand
}

func applyDeltaToMetrics(metrics map[string]*CommandMetrics, delta commandMetricDelta) {
	delta.NormalizedCmd = RedactSecrets(delta.NormalizedCmd)
	delta.Command = RedactSecrets(delta.Command)
	applySanitizedDeltaToMetrics(metrics, delta)
}

func applySanitizedDeltaToMetrics(metrics map[string]*CommandMetrics, delta commandMetricDelta) {
	normalizedKey, safeCommand := resolveSeriesKey(metrics, delta.NormalizedCmd, delta.Command)

	cmdMetrics, exists := metrics[normalizedKey]
	if !exists || cmdMetrics == nil {
		cmdMetrics = &CommandMetrics{
			Command:         safeCommand,
			NormalizedCmd:   normalizedKey,
			FirstSeen:       delta.Timestamp,
			FastestDuration: delta.Duration,
			SlowestDuration: delta.Duration,
		}
		metrics[normalizedKey] = cmdMetrics
	}

	cmdMetrics.InvocationCount++
	cmdMetrics.LastSeen = delta.Timestamp

	advisory := delta.Advisory || (!delta.Success && !delta.TimedOut && delta.ExitCode == AdvisoryWarningExitCode)
	switch {
	case delta.Success:
		cmdMetrics.SuccessCount++
	case advisory:
		cmdMetrics.AdvisoryCount++
	default:
		cmdMetrics.FailureCount++
	}
	if delta.TimedOut {
		cmdMetrics.TimeoutCount++
	}
	if delta.ExitCode != 0 {
		if cmdMetrics.ExitCodes == nil {
			cmdMetrics.ExitCodes = make(map[string]int)
		}
		cmdMetrics.ExitCodes[strconv.Itoa(delta.ExitCode)]++
	}
	if delta.ErrorClass != "" {
		if cmdMetrics.ErrorClasses == nil {
			cmdMetrics.ErrorClasses = make(map[string]int)
		}
		cmdMetrics.ErrorClasses[delta.ErrorClass]++
	}

	if delta.Duration < cmdMetrics.FastestDuration || cmdMetrics.FastestDuration == 0 {
		cmdMetrics.FastestDuration = delta.Duration
	}
	if delta.Duration > cmdMetrics.SlowestDuration {
		cmdMetrics.SlowestDuration = delta.Duration
	}

	if (delta.Success || advisory) && !delta.TimedOut {
		if cmdMetrics.AvgDuration == 0 {
			cmdMetrics.AvgDuration = delta.Duration
		} else {
			//nolint:gocritic // Documenting EMA formula for clarity
			cmdMetrics.AvgDuration = time.Duration(float64(cmdMetrics.AvgDuration)*0.9 + float64(delta.Duration)*0.1)
		}
		cmdMetrics.BaselineDuration = cmdMetrics.AvgDuration
	}

	if delta.MaxMemoryBytes > cmdMetrics.MaxMemoryBytes {
		cmdMetrics.MaxMemoryBytes = delta.MaxMemoryBytes
	}
	if cmdMetrics.AvgMemoryBytes == 0 {
		cmdMetrics.AvgMemoryBytes = delta.MaxMemoryBytes
	} else if delta.MaxMemoryBytes > 0 {
		cmdMetrics.AvgMemoryBytes = uint64(float64(cmdMetrics.AvgMemoryBytes)*0.9 + float64(delta.MaxMemoryBytes)*0.1)
	}

	if cmdMetrics.InvocationCount > 0 {
		cmdMetrics.ErrorRate = float64(cmdMetrics.FailureCount) / float64(cmdMetrics.InvocationCount) * 100
		cmdMetrics.TimeoutRate = float64(cmdMetrics.TimeoutCount) / float64(cmdMetrics.InvocationCount) * 100
	}
}

func (s *FileMetricsStore) applyDeltaInMemory(delta commandMetricDelta, deltaDay string, deltaFileSize int64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.windowDate == "" {
		s.windowDate = deltaDay
	}

	// Copy map header and copy-on-write only the single mutated entry so concurrent
	// lock-free readers holding the previous map snapshot never observe mutation.
	newMetrics := maps.Clone(s.loadMetricsMap())
	if newMetrics == nil {
		newMetrics = make(map[string]*CommandMetrics)
	}
	targetKey, _ := resolveSeriesKey(newMetrics, delta.NormalizedCmd, delta.Command)
	if existing, ok := newMetrics[targetKey]; ok && existing != nil {
		copied := *existing
		newMetrics[targetKey] = &copied
	}
	applySanitizedDeltaToMetrics(newMetrics, delta)
	s.metrics.Store(newMetrics)

	s.pendingDeltaRecords++
	maxRecords, maxBytes := s.compactionThresholds()
	return s.pendingDeltaRecords >= maxRecords || deltaFileSize >= maxBytes
}

func (s *FileMetricsStore) readBaselineSnapshot() (map[string]*CommandMetrics, string, error) {
	data, err := fileutil.ReadFile(s.filePath)
	if err != nil {
		if fileutil.IsNotExist(err) {
			return make(map[string]*CommandMetrics), "", nil
		}
		return nil, "", err
	}
	if len(data) == 0 {
		return make(map[string]*CommandMetrics), "", nil
	}

	var fileData struct {
		Metrics    map[string]*CommandMetrics `json:"metrics"`
		Updated    time.Time                  `json:"updated"`
		WindowDate string                     `json:"window_date,omitempty"`
	}
	if err := json.Unmarshal(data, &fileData); err != nil {
		logging.LogSwallowedError(err)
		return make(map[string]*CommandMetrics), "", nil
	}

	fileDate := fileData.WindowDate
	if fileDate == "" && !fileData.Updated.IsZero() {
		fileDate = fileData.Updated.UTC().Format("2006-01-02")
	}
	return cloneCommandMetricsMap(fileData.Metrics), fileDate, nil
}

func (s *FileMetricsStore) readDeltaRecords() ([]commandMetricDelta, bool, error) {
	deltaPath := s.deltaLogPath()
	f, err := fileutil.Open(deltaPath)
	if err != nil {
		if fileutil.IsNotExist(err) {
			return nil, false, nil
		}
		return nil, false, err
	}
	defer func() {
		if closeErr := f.Close(); closeErr != nil {
			logging.LogSwallowedError(closeErr)
		}
	}()

	reader := bufio.NewReader(f)
	deltas := make([]commandMetricDelta, 0)
	for {
		rawLine, readErr := reader.ReadBytes('\n')
		if trimmed := bytes.TrimSpace(rawLine); len(trimmed) > 0 {
			if delta, ok := parseMetricsDeltaLine(trimmed); ok {
				deltas = append(deltas, delta)
			}
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				break
			}
			return deltas, true, readErr
		}
	}
	return deltas, true, nil
}

func parseMetricsDeltaLine(trimmed []byte) (commandMetricDelta, bool) {
	var delta commandMetricDelta
	if unmarshalErr := json.Unmarshal(trimmed, &delta); unmarshalErr != nil {
		logging.LogSwallowedError(unmarshalErr)
		return commandMetricDelta{}, false
	}
	if isEmptyDelta(delta) {
		logging.LogSwallowedError(errfmt.Errorf("skipping empty metrics delta record"))
		return commandMetricDelta{}, false
	}
	return delta, true
}

func (s *FileMetricsStore) loadStateFromDiskUnlocked(referenceDate string) (loadedMetricsState, error) {
	metrics, windowDate, err := s.readBaselineSnapshot()
	if err != nil {
		return loadedMetricsState{}, err
	}
	deltas, hasDeltaFile, err := s.readDeltaRecords()
	if err != nil {
		return loadedMetricsState{}, err
	}

	rolled := false
	for _, delta := range deltas {
		deltaDay := deltaDayUTC(delta.Timestamp, referenceDate)
		if windowDate != "" && windowDate != deltaDay {
			if len(metrics) > 0 {
				if archiveErr := s.archiveRolledMetrics(metrics, windowDate); archiveErr != nil {
					logging.LogSwallowedError(archiveErr)
				}
			}
			metrics = make(map[string]*CommandMetrics)
			windowDate = deltaDay
			rolled = true
		} else if windowDate == "" {
			windowDate = deltaDay
		}
		applyDeltaToMetrics(metrics, delta)
	}

	if len(metrics) > 0 && windowDate != "" && windowDate != referenceDate {
		if archiveErr := s.archiveRolledMetrics(metrics, windowDate); archiveErr != nil {
			logging.LogSwallowedError(archiveErr)
		}
		metrics = make(map[string]*CommandMetrics)
		windowDate = referenceDate
		rolled = true
	} else if windowDate == "" {
		windowDate = referenceDate
	}

	return loadedMetricsState{
		metrics:      metrics,
		windowDate:   windowDate,
		deltaCount:   len(deltas),
		hasDeltaFile: hasDeltaFile,
		rolled:       rolled,
	}, nil
}

func (s *FileMetricsStore) compactUnlocked(referenceDate string) error {
	state, err := s.loadStateFromDiskUnlocked(referenceDate)
	if err != nil {
		return err
	}
	if err := s.saveMetrics(state.metrics, state.windowDate); err != nil {
		return err
	}
	if err := s.clearDeltaLog(); err != nil {
		return err
	}
	if state.rolled {
		if pruneErr := s.pruneChunks(); pruneErr != nil {
			logging.LogSwallowedError(pruneErr)
		}
	}

	s.setInMemoryState(cloneCommandMetricsMap(state.metrics), state.windowDate, 0)
	return nil
}

func (s *FileMetricsStore) recordWithDayRolloverUnlocked(delta commandMetricDelta, deltaDay string) error {
	inMemMetrics, inMemWindow := s.snapshotInMemoryState()

	state, err := s.loadStateFromDiskUnlocked(deltaDay)
	if err != nil {
		return err
	}

	if !state.rolled && len(inMemMetrics) > 0 && inMemWindow != "" && inMemWindow != deltaDay {
		if compactDate, dateErr := parseCompactMetricsDate(inMemWindow); dateErr == nil {
			chunkPath := filepath.Join(s.chunksDir, "command_metrics_"+compactDate+".json")
			if s.chunksDir == "" || !fileutil.Exists(chunkPath) {
				if archiveErr := s.archiveRolledMetrics(inMemMetrics, inMemWindow); archiveErr != nil {
					logging.LogSwallowedError(archiveErr)
				}
			}
		} else {
			logging.LogSwallowedError(dateErr)
		}
	}

	applyDeltaToMetrics(state.metrics, delta)
	state.windowDate = deltaDay

	if err := s.saveMetrics(state.metrics, deltaDay); err != nil {
		return err
	}
	if err := s.clearDeltaLog(); err != nil {
		return err
	}
	if pruneErr := s.pruneChunks(); pruneErr != nil {
		logging.LogSwallowedError(pruneErr)
	}

	s.setInMemoryState(cloneCommandMetricsMap(state.metrics), deltaDay, 0)
	return nil
}
