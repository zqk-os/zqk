package cas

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

// CASMetricsCollector collects CAS metrics and creates metric objects
type CASMetricsCollector struct {
	storage               MetricsStorageFacade
	collectionsTotal      atomic.Int64
	metricsCollectedTotal atomic.Int64
}

// NewCASMetricsCollector creates a new CAS metrics collector
func NewCASMetricsCollector(storage MetricsStorageFacade) *CASMetricsCollector {
	return &CASMetricsCollector{
		storage: storage,
	}
}

// GetCASCollectorStats returns lifetime counters for collections run and metrics collected.
func (c *CASMetricsCollector) GetCASCollectorStats() (collections, metrics int64) {
	return c.collectionsTotal.Load(), c.metricsCollectedTotal.Load()
}

// ObjectStorageMetricsCollector is a type alias for [CASMetricsCollector].
type ObjectStorageMetricsCollector = CASMetricsCollector

// NewObjectStorageMetricsCollector builds a collector for file-object storage metrics (same as [NewCASMetricsCollector]).
func NewObjectStorageMetricsCollector(storage MetricsStorageFacade) *ObjectStorageMetricsCollector {
	return NewCASMetricsCollector(storage)
}

// CollectMetrics creates a cas_metric object from current metrics snapshot
func (c *CASMetricsCollector) CollectMetrics(
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	windowStart, windowEnd time.Time,
) (string, error) {
	c.collectionsTotal.Add(1)
	if !metricsrecording.Enabled() {
		return "", nil
	}
	snapshot := GetObjectStorageMetrics().GetSnapshot()
	now, windowStartStr, windowEndStr := zqktime.WindowStrings(windowStart, windowEnd)

	// TODO: Create cas_metric builder when schema is defined.
	// For now, use command_metric as a temporary solution (similar to audit_metrics).
	schemaVersion, err := instance_builders.SchemaVersionForKind(objects.KindCommandMetric)
	if err != nil {
		return "", errfmt.Newf(ConstStreamFailedToGetLatestSchemaVersionForCommandMetric).Wrap(err)
	}

	builder := instance_builders.NewForKind(objects.KindCommandMetric, schemaVersion)
	metricID := c.resolveMetricID(ctx, now)
	title := fmt.Sprintf(ConstStreamCasMetricsIntOperationsFromStrToStr,
		snapshot.Creates+snapshot.Reads+snapshot.Updates+snapshot.Deletes,
		zqktime.FormatLayoutUTC(windowStart, zqktime.LayoutDateTimeSpace),
		zqktime.FormatLayoutUTC(windowEnd, zqktime.LayoutDateTimeSpace))

	populateCASMetricBuilder(builder, metricID, title, windowStartStr, windowEndStr, snapshot)

	instance, err := builder.Build()
	if err != nil {
		logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
		StorageLog(logger).Warn(LogEventStorageMetricsCASBuildFailed).
			WithError(err).
			Log()
		return "", errfmt.Newf(ConstStreamFailedToBuildCasMetricInstance).Wrap(err)
	}

	if err := c.storage.Create(ctx, secCtx, instance); err != nil {
		return "", errfmt.Newf(ConstStreamFailedToCreateCasMetric).Wrap(err)
	}

	id, ok := instance[objects.FieldKeyID].(string)
	if !ok {
		return "", errfmt.Errorf(ConstStreamMetricIdNotSetAfterCreation)
	}

	c.metricsCollectedTotal.Add(1)
	return id, nil
}

func (c *CASMetricsCollector) resolveMetricID(ctx context.Context, now time.Time) string {
	fileStorage, ok := c.storage.(idGenerator)
	if !ok || fileStorage.CASUsesContentAddressableStorage("command_metric") {
		return fmt.Sprintf("CMD-%d", now.UnixNano())
	}
	generatedID, err := fileStorage.CASGenerateID(ctx, "command_metric")
	if err != nil {
		return fmt.Sprintf("CMD-%d", now.UnixNano())
	}
	return generatedID
}

func populateCASMetricBuilder(
	builder instance_builders.InstanceBuilder,
	metricID, title, windowStartStr, windowEndStr string,
	snapshot CASMetricsSnapshot,
) {
	totalOps := snapshot.Creates + snapshot.Reads + snapshot.Updates + snapshot.Deletes
	totalFailures := snapshot.CreateFailures + snapshot.ReadFailures + snapshot.UpdateFailures + snapshot.DeleteFailures
	avgTime, maxTime, minTime := computeCASMetricDurations(snapshot)

	var errorRate float64
	if totalOps > 0 {
		errorRate = float64(totalFailures) / float64(totalOps) * 100
	}

	builder.SetID(metricID).
		SetField(MetricFieldTitle, title).
		SetField(MetricFieldMetricType, StorageMetricTypePerformance).
		SetField(MetricFieldSource, CASSystemMetricSource).
		SetField(MetricFieldTags, []string{StorageMetricTagCAS, StorageMetricTagStorage, StorageMetricTypePerformance, StorageMetricTagContentAddressable}).
		SetField(MetricFieldCollectionCount, totalOps).
		SetField(MetricFieldFirstSeen, windowStartStr).
		SetField(MetricFieldLastSeen, windowEndStr).
		SetField(objects.FieldKeyCommand, ConstStreamCasOperations).
		SetField(objects.FieldKeyNormalizedCmd, ConstStreamCasOperations).
		SetField(objects.FieldKeyInvocationCount, int(totalOps)).
		SetField(objects.FieldKeySuccessCount, int(totalOps-totalFailures)).
		SetField(objects.FieldKeyFailureCount, int(totalFailures)).
		SetField(objects.FieldKeyAvgDurationSeconds, avgTime.Seconds()).
		SetField(objects.FieldKeySlowestDurationSeconds, maxTime.Seconds()).
		SetField(objects.FieldKeyFastestDurationSeconds, minTime.Seconds()).
		SetField(objects.FieldKeyBaselineDurationSeconds, avgTime.Seconds()).
		SetField(objects.FieldKeyErrorRate, errorRate).
		SetField(objects.FieldKeyTimeoutRate, 0.0).
		SetField(objects.FieldKeyTimeoutCount, 0)

	for k, v := range buildCASMetricMetadata(snapshot, windowStartStr, windowEndStr) {
		builder.SetField(k, v)
	}
}

func computeCASMetricDurations(snapshot CASMetricsSnapshot) (avgTime, maxTime, minTime time.Duration) {
	if snapshot.AvgIndexTime > 0 {
		avgTime = snapshot.AvgIndexTime
	} else {
		avgTime = (snapshot.AvgCreateTime + snapshot.AvgReadTime + snapshot.AvgUpdateTime + snapshot.AvgDeleteTime) / 4
	}

	if snapshot.MaxIndexTime > 0 {
		maxTime = snapshot.MaxIndexTime
	} else {
		maxTime = max(snapshot.MaxCreateTime, snapshot.MaxReadTime, snapshot.MaxUpdateTime, snapshot.MaxDeleteTime)
	}

	minTime = snapshot.MaxCreateTime
	for _, candidate := range []time.Duration{snapshot.MaxReadTime, snapshot.MaxUpdateTime, snapshot.MaxDeleteTime} {
		if candidate > 0 && (minTime == 0 || candidate < minTime) {
			minTime = candidate
		}
	}
	return avgTime, maxTime, minTime
}

func buildCASMetricMetadata(snapshot CASMetricsSnapshot, windowStartStr, windowEndStr string) map[string]any {
	return map[string]any{
		ConstStreamContentAddressedPuts:                   snapshot.Creates,
		ConstStreamContentAddressedReads:                  snapshot.Reads,
		ConstStreamContentAddressedUpdates:                snapshot.Updates,
		ConstStreamContentAddressedDeletes:                snapshot.Deletes,
		ConstStreamListingIndexSetMappings:                snapshot.SetMappings,
		ConstStreamListingIndexRemoveMappings:             snapshot.RemoveMappings,
		ConstStreamListingIndexLoads:                      snapshot.IndexLoads,
		ConstStreamListingIndexSaves:                      snapshot.IndexSaves,
		ConstStreamListingIndexReloads:                    snapshot.IndexReloads,
		ConstStreamListingIndexReloadsDuringSet:           snapshot.IndexReloadsDuringSetMapping,
		ConstStreamListingIndexMergeOperations:            snapshot.IndexMergeOperations,
		ConstStreamListingIndexEntriesAdded:               snapshot.IndexEntriesAdded,
		ConstStreamListingIndexEntriesRemoved:             snapshot.IndexEntriesRemoved,
		ConstStreamListingIndexSize:                       snapshot.IndexSize,
		ConstStreamListingIndexLockContention:             snapshot.IndexLockContention,
		ConstStreamListingIndexFileLockAcquisitions:       snapshot.IndexFileLockAcquisitions,
		ConstStreamListingIndexFileLockFailures:           snapshot.IndexFileLockFailures,
		ConstStreamContentAddressedAvgPutTimeMs:           snapshot.AvgCreateTime.Seconds() * 1000,
		ConstStreamContentAddressedAvgReadTimeMs:          snapshot.AvgReadTime.Seconds() * 1000,
		ConstStreamContentAddressedAvgUpdateTimeMs:        snapshot.AvgUpdateTime.Seconds() * 1000,
		ConstStreamContentAddressedAvgDeleteTimeMs:        snapshot.AvgDeleteTime.Seconds() * 1000,
		ConstStreamListingIndexAvgTimeMs:                  snapshot.AvgIndexTime.Seconds() * 1000,
		ConstStreamContentAddressedMaxPutTimeMs:           snapshot.MaxCreateTime.Seconds() * 1000,
		ConstStreamContentAddressedMaxReadTimeMs:          snapshot.MaxReadTime.Seconds() * 1000,
		ConstStreamContentAddressedMaxUpdateTimeMs:        snapshot.MaxUpdateTime.Seconds() * 1000,
		ConstStreamContentAddressedMaxDeleteTimeMs:        snapshot.MaxDeleteTime.Seconds() * 1000,
		ConstStreamListingIndexMaxTimeMs:                  snapshot.MaxIndexTime.Seconds() * 1000,
		ConstStreamListingIndexLockWaitTimeMs:             snapshot.IndexLockWaitTime.Seconds() * 1000,
		ConstStreamListingIndexFileLockWaitTimeMs:         snapshot.IndexFileLockWaitTime.Seconds() * 1000,
		ConstStreamContentAddressedMeasurementWindowStart: windowStartStr,
		ConstStreamContentAddressedMeasurementWindowEnd:   windowEndStr,
	}
}

// CollectAndReset collects metrics and resets the metrics counter
// This is useful for periodic collection (e.g., hourly, daily)
func (c *CASMetricsCollector) CollectAndReset(
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	windowStart, windowEnd time.Time,
) (string, error) {
	return metricsrecording.CollectAndReset(
		func() (string, error) {
			return c.CollectMetrics(ctx, secCtx, windowStart, windowEnd)
		},
		ResetObjectStorageMetrics,
	)
}

type idGenerator interface {
	CASUsesContentAddressableStorage(kind string) bool
	CASGenerateID(ctx context.Context, kind string) (string, error)
}
