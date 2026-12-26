package storage

import (
	"context"
	"fmt"
	"sync/atomic"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/metricsrecording"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/specbuilder/instance_builders"
	"github.com/zqk-os/zqk/pkg/zqktime"
)

// File lock metric constants are now in metrics_constants.go

var (
	fileLockSchemaVersion = instance_builders.SchemaVersionForKind
	fileLockNewBuilder    = instance_builders.NewForKind
	fileLockUsesCAS       = func(f *FileObjectStorage, kind string) bool {
		return f.usesContentAddressableStorage(kind)
	}
)

// FileLockMetricsCollector collects file lock metrics and creates metric objects
type FileLockMetricsCollector struct {
	storage               ObjectStorageProvider
	collectionsTotal      atomic.Int64
	metricsCollectedTotal atomic.Int64
}

// NewFileLockMetricsCollector creates a new file lock metrics collector
func NewFileLockMetricsCollector(storage ObjectStorageProvider) *FileLockMetricsCollector {
	return &FileLockMetricsCollector{
		storage: storage,
	}
}

// GetCollectorStats returns lifetime counters for collections attempted and metrics created.
func (c *FileLockMetricsCollector) GetCollectorStats() (collections, metrics int64) {
	return c.collectionsTotal.Load(), c.metricsCollectedTotal.Load()
}

// CollectMetrics creates a file_lock_metric object from current metrics snapshot
func (c *FileLockMetricsCollector) CollectMetrics(
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	windowStart, windowEnd time.Time,
) (string, error) {
	c.collectionsTotal.Add(1)
	if !metricsrecording.Enabled() {
		return "", nil
	}

	instance, err := c.buildFileLockMetricInstance(ctx, windowStart, windowEnd)
	if err != nil {
		return "", err
	}

	if err := c.storage.Create(ctx, secCtx, instance); err != nil {
		return "", errfmt.Newf(ConstMiscFailedToCreateFileLockMetric).Wrap(err)
	}

	c.metricsCollectedTotal.Add(1)
	return extractMetricInstanceID(instance)
}

func (c *FileLockMetricsCollector) resolveFileLockMetricID(ctx context.Context, now time.Time) string {
	fileStorage, ok := c.storage.(*FileObjectStorage)
	if !ok || fileLockUsesCAS(fileStorage, MetricKindFileLockMetric) {
		return fmt.Sprintf("FLM-%d", now.UnixNano())
	}
	generatedID, err := fileStorage.generateID(ctx, MetricKindFileLockMetric)
	if err != nil {
		return fmt.Sprintf("FLM-%d", now.UnixNano())
	}
	return generatedID
}

func (c *FileLockMetricsCollector) buildFileLockMetricInstance(
	ctx context.Context,
	windowStart, windowEnd time.Time,
) (map[string]any, error) {
	snapshot, derived := GetFileLockSnapshotAndDerived()
	title := fmt.Sprintf(ConstMiscFileLockMetricsDAcquisitionsFromSToS,
		snapshot.TotalAcquisitions,
		zqktime.FormatLayoutUTC(windowStart, zqktime.LayoutDateTimeSpace),
		zqktime.FormatLayoutUTC(windowEnd, zqktime.LayoutDateTimeSpace))
	now, windowStartStr, windowEndStr := zqktime.WindowStrings(windowStart, windowEnd)

	schemaVersion, err := fileLockSchemaVersion(MetricKindFileLockMetric)
	if err != nil {
		return nil, errfmt.Newf(ConstMiscFailedToGetLatestSchemaVersionForFileLoc).Wrap(err)
	}

	builder := fileLockNewBuilder(MetricKindFileLockMetric, schemaVersion)
	builder.SetID(c.resolveFileLockMetricID(ctx, now)).
		SetStatus("completed").
		SetField(MetricFieldTitle, title).
		SetField(MetricFieldMetricType, StorageMetricTypePerformance).
		SetField(MetricFieldSource, FileLockMetricSource).
		SetField(MetricFieldTags, []string{StorageMetricTagFileLock, StorageMetricTagConcurrency, StorageMetricTypePerformance}).
		SetField(MetricFieldCollectionCount, 1).
		SetField(MetricFieldFirstSeen, windowStartStr).
		SetField(MetricFieldLastSeen, windowEndStr).
		SetField(objects.FieldKeyTotalAcquisitions, int(snapshot.TotalAcquisitions)).
		SetField(objects.FieldKeyTotalFailures, int(snapshot.TotalFailures)).
		SetField(objects.FieldKeyTotalTimeouts, int(snapshot.TotalTimeouts)).
		SetField(objects.FieldKeyTotalContention, int(snapshot.TotalContention)).
		SetField(objects.FieldKeyAvgAcquisitionTimeMs, float64(derived.AvgAcquisitionTime.Nanoseconds())/1e6).
		SetField(objects.FieldKeyAvgWaitTimeMs, float64(derived.AvgWaitTime.Nanoseconds())/1e6).
		SetField(objects.FieldKeyMaxAcquisitionTimeMs, float64(snapshot.MaxAcquisitionTime.Nanoseconds())/1e6).
		SetField(objects.FieldKeyMaxWaitTimeMs, float64(snapshot.MaxWaitTime.Nanoseconds())/1e6).
		SetField(objects.FieldKeyContentionRate, derived.ContentionRate*100).
		SetField(objects.FieldKeySuccessRate, derived.SuccessRate*100).
		SetField(objects.FieldKeyPeakContention, int(snapshot.PeakContention)).
		SetField(objects.FieldKeyMeasurementWindowStart, windowStartStr).
		SetField(objects.FieldKeyMeasurementWindowEnd, windowEndStr)

	instance, err := builder.Build()
	if err != nil {
		logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
		StorageLog(logger).Warn(LogEventStorageMetricsFileLockBuildFailed).
			WithError(err).
			Log()
		return nil, errfmt.Newf(ConstMiscFailedToBuildFileLockMetricInstance).Wrap(err)
	}
	return instance, nil
}

// CollectAndReset collects metrics and resets the metrics counter
// This is useful for periodic collection (e.g., hourly, daily)
func (c *FileLockMetricsCollector) CollectAndReset(
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	windowStart, windowEnd time.Time,
) (string, error) {
	return metricsrecording.CollectAndReset(
		func() (string, error) {
			return c.CollectMetrics(ctx, secCtx, windowStart, windowEnd)
		},
		ResetFileLockMetrics,
	)
}
