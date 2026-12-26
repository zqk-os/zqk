// Extracted from audit_metrics.go (BLI-CEF-STORAGE-DECOMPOSE-001).
package storage

import (
	"context"
	"fmt"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/metricsrecording"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/specbuilder/instance_builders"
	"github.com/zqk-os/zqk/pkg/storage/audit"
	"github.com/zqk-os/zqk/pkg/zqktime"
)

func (c *AuditMetricsCollector) CollectMetrics(
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	windowStart, windowEnd time.Time,
) (string, error) {
	if !metricsrecording.Enabled() {
		return "", nil
	}
	st := c.getStorage()
	metricObj, err := c.buildCommandMetricObject(ctx, st, windowStart, windowEnd)
	if err != nil {
		return "", err
	}
	if st == nil {
		return "", errfmt.Errorf(ErrMsgStorageNotConfigured)
	}

	// Create metric asynchronously (non-blocking) using goroutine pattern
	metricIDChan := make(chan string, 1)
	errChan := make(chan error, 1)

	goroutinelabels.NewGoroutine(OpNameAuditMetricsCollectorAsync, DescAuditMetricsAsync).
		StartWithContext(ctx, func(ctx context.Context) error {
			if err := c.metrics().Create(ctx, secCtx, metricObj); err != nil {
				errChan <- errfmt.Newf(ErrMsgCreateMetricObject).Wrap(err)
				return nil
			}
			id, ok := metricObj[objects.FieldKeyID].(string)
			if !ok {
				errChan <- errfmt.Errorf(ErrMsgMetricIDNotSet)
				return nil
			}
			metricIDChan <- id
			return nil
		})

	return audit.AwaitCreate(ctx, DefaultAuditMetricTimeout, errfmt.Errorf(ErrMsgMetricTimeout, DefaultAuditMetricTimeout), metricIDChan, errChan)
}

func (c *AuditMetricsCollector) buildCommandMetricObject(
	ctx context.Context,
	st ObjectStorageProvider,
	windowStart, windowEnd time.Time,
) (map[string]any, error) {
	snapshot := c.GetSnapshot()
	dur := snapshot.DurationSeconds()
	title := fmt.Sprintf(DescAuditMetricsTitleFmt,
		snapshot.EventsCreated,
		zqktime.FormatLayoutUTC(windowStart, zqktime.LayoutDateTimeSpace),
		zqktime.FormatLayoutUTC(windowEnd, zqktime.LayoutDateTimeSpace))
	now, windowStartStr, windowEndStr := zqktime.WindowStrings(windowStart, windowEnd)

	schemaVersion, err := instance_builders.SchemaVersionForKind(objects.KindCommandMetric)
	if err != nil {
		return nil, errfmt.Newf(ErrMsgGetLatestSchemaFmt).Wrap(err)
	}

	builder := instance_builders.NewForKind(objects.KindCommandMetric, schemaVersion)
	var generatedID string
	if fileStorage, ok := st.(*FileObjectStorage); ok && !fileStorage.usesContentAddressableStorage(objects.KindCommandMetric) {
		if id, genErr := fileStorage.generateID(ctx, objects.KindCommandMetric); genErr == nil {
			generatedID = id
		}
	}
	metricID := audit.ChooseMetricID(generatedID, PrefixCommand, now)

	builder.SetID(metricID).
		SetField(MetricFieldTitle, title).
		SetField(MetricFieldMetricType, StorageMetricTypeSystem).
		SetField(MetricFieldSource, AuditSystemMetricSource).
		SetField(MetricFieldTags, []string{StorageMetricTagSystem, StorageMetricTagAudit, StorageMetricTagEvents}).
		SetField(MetricFieldCollectionCount, snapshot.EventsCreated).
		SetField(MetricFieldFirstSeen, windowStartStr).
		SetField(MetricFieldLastSeen, windowEndStr).
		SetField(objects.FieldKeyCommand, ValueAuditEventCollection).
		SetField(objects.FieldKeyNormalizedCmd, ValueAuditEventCollection).
		SetField(objects.FieldKeyInvocationCount, int(snapshot.EventsCreated)).
		SetField(objects.FieldKeySuccessCount, int(snapshot.SuccessCount())).
		SetField(objects.FieldKeyFailureCount, int(snapshot.EventsFailed)).
		SetField(objects.FieldKeyAvgDurationSeconds, dur.Avg).
		SetField(objects.FieldKeySlowestDurationSeconds, dur.Slowest).
		SetField(objects.FieldKeyFastestDurationSeconds, dur.Fastest).
		SetField(objects.FieldKeyBaselineDurationSeconds, dur.Baseline).
		SetField(objects.FieldKeyErrorRate, snapshot.FailureRate()).
		SetField(objects.FieldKeyTimeoutRate, 0.0).
		SetField(objects.FieldKeyTimeoutCount, 0)

	metricObj, err := builder.Build()
	if err != nil {
		logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
		StorageLog(logger).Warn(LogEventStorageMetricsCommandBuildFailed).
			WithError(err).
			Log()
		return nil, errfmt.Newf(ErrMsgBuildCommandMetric).Wrap(err)
	}
	audit.AttachCommandMetricMetadata(metricObj, snapshot, windowEnd.Sub(windowStart).Seconds())
	return metricObj, nil
}

// CollectAndReset collects metrics and resets the metrics counter
// This is useful for periodic collection (e.g., hourly, daily)
func (c *AuditMetricsCollector) CollectAndReset(
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	windowStart, windowEnd time.Time,
) (string, error) {
	return metricsrecording.CollectAndReset(
		func() (string, error) {
			return c.CollectMetrics(ctx, secCtx, windowStart, windowEnd)
		},
		func() {
			c.eventsCreated.Store(0)
			c.eventsCreatedCAS.Store(0)
			c.eventsCreatedID.Store(0)
			c.eventsFailed.Store(0)
			c.eventsValidated.Store(0)
			c.eventsSkipped.Store(0)
			c.eventsDuplicated.Store(0)
			c.eventsMerged.Store(0)
			c.totalCreationTime.Store(0)
			c.maxCreationTime.Store(0)
			c.creationEvents.Store(0)
			c.updateEvents.Store(0)
			c.deleteEvents.Store(0)
			c.bulkEvents.Store(0)
			c.systemEvents.Store(0)
			c.otherEvents.Store(0)
		},
	)
}
