package snapshot

import (
	"context"
	"maps"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/zqk-os/zqk/pkg/concurrency"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	defaultExpandWorkers  = 10
	maxExpandQueueSize    = 2000
	checksumPreviewLength = 16
)

// ExpandCompletionData captures completion metrics for snapshot expansion events.
type ExpandCompletionData struct {
	OutputDir       string
	ObjectsExpanded int
	ObjectsWritten  int
	ObjectsSkipped  int
	TotalDuration   time.Duration
	ExpandDuration  time.Duration
	WriteDuration   time.Duration
	Throughput      float64
	Workers         int
}

// ExpandEventData holds shared event metadata for logging, audit, and metrics.
type ExpandEventData struct {
	LoggingFields []logging.Field
	AuditMetadata map[string]any
	MetricsData   map[string]any
}

// ExpandEvent is delivered to an optional EventEmitter callback during Expand.
type ExpandEvent struct {
	OperationID   string
	OperationType string
	Status        string
	EventData     ExpandEventData
	Err           error
	Duration      time.Duration
}

// ExpandOptions configures compressed snapshot verification and expansion.
type ExpandOptions struct {
	CSnapFile    string
	ProjectRoot  string
	OutputDir    string
	ShowObject   int
	VerifyOnly   bool
	Logger       logging.Logger
	EventEmitter func(ExpandEvent)
}

// ExpandResult summarizes the outcome of Expand.
type ExpandResult struct {
	ObjectsExpanded int
	ObjectsWritten  int
	ObjectsSkipped  int
}

func resolveLogger(logger logging.Logger) logging.Logger {
	if logger != nil {
		return logger
	}
	return logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
}

func checksumPreview(checksum string) string {
	if len(checksum) > checksumPreviewLength {
		return checksum[:checksumPreviewLength] + "..."
	}
	return checksum
}

func emitExpandEvent(emitter func(ExpandEvent), ev ExpandEvent) {
	if emitter != nil {
		emitter(ev)
	}
}

// Expand reads, verifies, optionally prints, or writes expanded objects from a .csnap file.
func Expand(ctx context.Context, opts ExpandOptions) (*ExpandResult, error) {
	ctx = concurrency.ContextOrBackground(ctx)
	logger := resolveLogger(opts.Logger)
	if strings.TrimSpace(opts.CSnapFile) == "" {
		return nil, errfmt.Errorf("compressed snapshot file path is empty")
	}
	if _, err := fileutil.Stat(opts.CSnapFile); fileutil.IsNotExist(err) {
		return nil, errfmt.Errorf("compressed snapshot file not found: %s", opts.CSnapFile)
	}

	relSnapPath := opts.CSnapFile
	if opts.ProjectRoot != "" {
		if rel, err := filepath.Rel(opts.ProjectRoot, opts.CSnapFile); err == nil {
			relSnapPath = rel
		}
	}
	startTime := time.Now()
	emitExpandEvent(opts.EventEmitter, ExpandEvent{
		OperationID:   "snapshot_expand_start",
		OperationType: "snapshot_expand",
		Status:        "start",
		EventData:     BuildExpandEventData(opts.CSnapFile, relSnapPath, startTime, nil, nil, nil),
	})

	logging.Fluent(logger).Info("Reading compressed snapshot").File(opts.CSnapFile).Log()
	expandStartTime := time.Now()
	cs, err := storage.ReadCompressedSnapshot(opts.CSnapFile)
	if err != nil {
		emitExpandEvent(opts.EventEmitter, ExpandEvent{
			OperationID:   "snapshot_expand_error",
			OperationType: "snapshot_expand",
			Status:        "error",
			EventData:     BuildExpandEventData(opts.CSnapFile, relSnapPath, time.Now(), err, nil, nil),
			Err:           err,
		})
		return nil, errfmt.Newf("failed to read compressed snapshot").Wrap(err)
	}
	expandDuration := time.Since(expandStartTime)
	logSnapshotHeader(logger, cs)

	if opts.VerifyOnly {
		logging.Fluent(logger).Info("Snapshot verified successfully").Log()
		return &ExpandResult{}, nil
	}
	return expandAndHandleOutput(ctx, opts, logger, cs, relSnapPath, startTime, expandDuration)
}

func logSnapshotHeader(logger logging.Logger, cs *storage.CompressedSnapshot) {
	logging.Fluent(logger).Info("Compressed snapshot information").
		String("format_version", cs.Header.FormatVersion).
		String("timestamp", cs.Header.Timestamp.Format("2006-01-02 15:04:05 UTC")).
		ObjectCount(cs.Header.ObjectCount).
		Int("dictionary_size", cs.Header.DictionarySize).
		String("compression_algo", cs.Header.CompressionAlgo).
		String("checksum_preview", checksumPreview(cs.Header.Checksum)).
		Log()
	logging.Fluent(logger).Debug("Loaded compressed snapshot").
		String("format_version", cs.Header.FormatVersion).
		ObjectCount(cs.Header.ObjectCount).
		Int("dictionary_size", cs.Header.DictionarySize).
		Log()
}

func expandAndHandleOutput(
	ctx context.Context,
	opts ExpandOptions,
	logger logging.Logger,
	cs *storage.CompressedSnapshot,
	relSnapPath string,
	startTime time.Time,
	expandDuration time.Duration,
) (*ExpandResult, error) {
	logging.Fluent(logger).Info("Expanding snapshot").Log()
	expanded, err := cs.Expand()
	if err != nil {
		logging.Fluent(logger).Error("Failed to expand snapshot", err).Log()
		return nil, errfmt.Newf("failed to expand snapshot").Wrap(err)
	}
	logging.Fluent(logger).Info("Snapshot expanded successfully").ObjectCount(len(expanded)).Log()

	if opts.ShowObject >= 0 {
		if opts.ShowObject >= len(expanded) {
			return nil, errfmt.Errorf("object index %d out of range (0-%d)", opts.ShowObject, len(expanded)-1)
		}
		obj := expanded[opts.ShowObject]
		id, _ := obj[objects.FieldKeyID].(string)
		kind, _ := obj[objects.FieldKeyKind].(string)
		title, _ := obj[objects.FieldKeyTitle].(string)
		logging.Fluent(logger).Info("Object at index").Index(opts.ShowObject).ObjectID(id).Kind(kind).Title(title).Log()
		return &ExpandResult{ObjectsExpanded: len(expanded)}, nil
	}

	if opts.OutputDir == "" {
		logExpandedSummary(logger, expanded)
		return &ExpandResult{ObjectsExpanded: len(expanded)}, nil
	}

	writeStartTime := time.Now()
	written, skipped, err := WriteExpandedObjects(ctx, expanded, opts.OutputDir, defaultExpandWorkers, logger)
	if err != nil {
		return nil, err
	}
	writeDuration := time.Since(writeStartTime)
	totalDuration := time.Since(startTime)
	relOutputDir := opts.OutputDir
	if opts.ProjectRoot != "" && opts.ProjectRoot != "." {
		if rel, rerr := filepath.Rel(opts.ProjectRoot, opts.OutputDir); rerr == nil {
			relOutputDir = rel
		}
	}
	throughput := 0.0
	if totalDuration > 0 {
		throughput = float64(written) / totalDuration.Seconds()
	}
	completeData := BuildExpandEventData(opts.CSnapFile, relSnapPath, time.Now(), nil, &ExpandCompletionData{
		OutputDir:       relOutputDir,
		ObjectsExpanded: len(expanded),
		ObjectsWritten:  written,
		ObjectsSkipped:  skipped,
		TotalDuration:   totalDuration,
		ExpandDuration:  expandDuration,
		WriteDuration:   writeDuration,
		Throughput:      throughput,
		Workers:         defaultExpandWorkers,
	}, nil)
	emitExpandEvent(opts.EventEmitter, ExpandEvent{
		OperationID:   "snapshot_expand_complete",
		OperationType: "snapshot_expand",
		Status:        "complete",
		EventData:     completeData,
		Duration:      totalDuration,
	})
	logging.Fluent(logger).Info("Wrote objects to directory").Written(written).OutputDir(opts.OutputDir).Log()
	return &ExpandResult{
		ObjectsExpanded: len(expanded),
		ObjectsWritten:  written,
		ObjectsSkipped:  skipped,
	}, nil
}

func logExpandedSummary(logger logging.Logger, expanded []map[string]any) {
	logging.Fluent(logger).Info("Expanded objects summary").Count(len(expanded)).Log()
	for i, obj := range expanded {
		id := "unknown"
		kind := "unknown"
		if idVal, ok := obj[objects.FieldKeyID].(string); ok {
			id = idVal
		}
		if kindVal, ok := obj[objects.FieldKeyKind].(string); ok {
			kind = kindVal
		}
		logging.Fluent(logger).Info("Expanded object").Index(i + 1).ObjectID(id).Kind(kind).Log()
	}
}

// WriteExpandedObjects writes expanded objects to outputDir partitioned by kind directory.
func WriteExpandedObjects(
	ctx context.Context,
	expanded []map[string]any,
	outputDir string,
	numWorkers int,
	logger logging.Logger,
) (written, skipped int, err error) {
	if strings.TrimSpace(outputDir) == "" {
		return 0, 0, errfmt.Errorf("output directory is empty")
	}
	ctx = concurrency.ContextOrBackground(ctx)
	logger = resolveLogger(logger)
	if numWorkers <= 0 {
		numWorkers = defaultExpandWorkers
	}
	if err := fileutil.MkdirAll(outputDir, paths.DirPerm755); err != nil {
		logging.Fluent(logger).Error("Failed to create output directory", err).OutputDir(outputDir).Log()
		return 0, 0, errfmt.Newf("failed to create output directory").Wrap(err)
	}

	var wg sync.WaitGroup
	var mu sync.Mutex
	var firstError error
	recordErr := func(e error) {
		mu.Lock()
		if firstError == nil {
			firstError = e
		}
		mu.Unlock()
	}

	writeOne := func(obj map[string]any, idx int) {
		okWritten, werr := writeExpandedObject(outputDir, obj, idx, logger)
		if werr != nil {
			recordErr(werr)
			return
		}
		mu.Lock()
		if okWritten {
			written++
		} else {
			skipped++
		}
		mu.Unlock()
	}

	queueSize := min(max(len(expanded), numWorkers), maxExpandQueueSize)
	pool := goroutinelabels.NewPool(goroutinelabels.DefaultBudget(), "snapshot_expand_worker", "expanding snapshot objects", numWorkers, queueSize)
	pool.Start(ctx)
	for i, obj := range expanded {
		if ctx.Err() != nil {
			break
		}
		item := obj
		idx := i
		wg.Add(1)
		submitErr := pool.Submit(ctx, func(context.Context) error {
			defer wg.Done()
			writeOne(item, idx)
			return nil
		})
		if submitErr != nil {
			wg.Done()
			if ctx.Err() != nil {
				break
			}
			wg.Wait()
			pool.Stop()
			return written, skipped, errfmt.Newf("submitting snapshot expand work").Wrap(submitErr)
		}
	}
	wg.Wait()
	pool.Stop()

	if firstError != nil {
		logging.Fluent(logger).Error("Error during parallel write", firstError).Log()
		return written, skipped, firstError
	}
	if skipped > 0 {
		logging.Fluent(logger).Warn("Skipped objects during expansion").SkippedCount(skipped).Log()
	}
	logging.Fluent(logger).Info("Successfully wrote objects to directory").
		WrittenCount(written).SkippedCount(skipped).OutputDir(outputDir).Log()
	return written, skipped, nil
}

func writeExpandedObject(outputDir string, obj map[string]any, idx int, logger logging.Logger) (bool, error) {
	if obj == nil {
		return false, nil
	}
	kind, ok := obj[objects.FieldKeyKind].(string)
	if !ok || kind == "" {
		return false, nil
	}
	id, ok := obj[objects.FieldKeyID].(string)
	if !ok || id == "" {
		logging.Fluent(logger).Debug("Skipping object with missing ID").Kind(kind).JobIdx(idx).Log()
		return false, nil
	}
	dirName := objects.GetDirectoryFromKind(kind)
	if dirName == "" {
		logging.Fluent(logger).Debug("Skipping object with unknown kind").ObjectID(id).Kind(kind).Log()
		return false, nil
	}
	kindDir := filepath.Join(outputDir, dirName)
	if err := fileutil.MkdirAll(kindDir, paths.DirPerm755); err != nil {
		logging.Fluent(logger).Error("Failed to create kind directory", err).KindDir(kindDir).Log()
		return false, errfmt.Errorf("failed to create kind directory %s: %w", kindDir, err)
	}
	data, err := yaml.Marshal(obj)
	if err != nil {
		logging.Fluent(logger).Error("Failed to marshal object", err).ObjectID(id).Kind(kind).Log()
		return false, errfmt.Errorf("failed to marshal object %s: %w", id, err)
	}
	filePath := filepath.Join(kindDir, id+".yaml")
	if err := fileutil.WriteFile(filePath, data, paths.FilePerm644); err != nil { //nolint:gosec // Object files use readable permissions matching existing CLI parity
		logging.Fluent(logger).Error("Failed to write object file", err).FilePath(filePath).ObjectID(id).Log()
		return false, errfmt.Errorf("failed to write object %s: %w", id, err)
	}
	return true, nil
}

// BuildExpandEventData builds shared logging, audit, and metrics payloads for snapshot expansion events.
func BuildExpandEventData(
	snapshot string,
	snapshotPath string,
	timestamp time.Time,
	err error,
	completionData *ExpandCompletionData,
	metricsOnlyData map[string]any,
) ExpandEventData {
	eventType := "snapshot_expand_start"
	if err != nil {
		eventType = "snapshot_expand_error"
	} else if completionData != nil {
		eventType = "snapshot_expand_complete"
	}

	loggingFields := []logging.Field{
		logging.String("event", eventType),
		logging.String("snapshot", snapshot),
		logging.String("snapshot_path", snapshotPath),
	}
	auditMetadata := map[string]any{
		objects.FieldKeySource:  "cli",
		objects.FieldKeyCommand: paths.CLIUsage("system", "snapshot-expand"),
		"snapshot":              snapshot,
		"timestamp":             timestamp.Format(time.RFC3339),
	}
	metricsData := map[string]any{
		"snapshot": snapshot,
	}

	if err != nil {
		loggingFields = append(loggingFields, logging.Error(err))
		auditMetadata["error"] = err.Error()
	}
	if completionData != nil {
		loggingFields = append(loggingFields,
			logging.String("output_dir", completionData.OutputDir),
			logging.Int("objects_expanded", completionData.ObjectsExpanded),
			logging.Int("objects_written", completionData.ObjectsWritten),
			logging.Int("objects_skipped", completionData.ObjectsSkipped),
			logging.Field{Key: "duration_seconds", Value: completionData.TotalDuration.Seconds()},
			logging.Field{Key: "throughput", Value: completionData.Throughput},
		)
		auditMetadata["output_dir"] = completionData.OutputDir
		auditMetadata["objects_expanded"] = completionData.ObjectsExpanded
		auditMetadata["objects_written"] = completionData.ObjectsWritten
		auditMetadata["objects_skipped"] = completionData.ObjectsSkipped
		auditMetadata[objects.FieldKeyDurationSeconds] = completionData.TotalDuration.Seconds()
		auditMetadata["duration_ns"] = completionData.TotalDuration.Nanoseconds()

		metricsData["output_dir"] = completionData.OutputDir
		metricsData["objects_expanded"] = completionData.ObjectsExpanded
		metricsData["objects_written"] = completionData.ObjectsWritten
		metricsData["objects_skipped"] = completionData.ObjectsSkipped
		metricsData["workers"] = completionData.Workers
		metricsData["total_duration_sec"] = completionData.TotalDuration.Seconds()
		metricsData["expand_duration_sec"] = completionData.ExpandDuration.Seconds()
		metricsData["write_duration_sec"] = completionData.WriteDuration.Seconds()
		metricsData["throughput"] = completionData.Throughput
	}
	maps.Copy(metricsData, metricsOnlyData)
	return ExpandEventData{
		LoggingFields: loggingFields,
		AuditMetadata: auditMetadata,
		MetricsData:   metricsData,
	}
}
