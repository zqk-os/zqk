package scheduler

import (
	"context"
	"strings"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	storagepkg "github.com/zqk-os/zqk/pkg/storage"
)

// ChangeJournalAggregationHandler aggregates change journal entries
type ChangeJournalAggregationHandler struct {
	storage storagepkg.ObjectStorageProvider
	logger  logging.Logger
}

// preExecutionHealthCheck performs health checks before job execution
// This helps identify issues that could cause job failures
func (h *ChangeJournalAggregationHandler) preExecutionHealthCheck(ctx context.Context, job *ScheduledJob, metricKind string) error {
	return preExecutionHealthCheck(ctx, h.storage, h.logger, job, metricKind)
}

// NewChangeJournalAggregationHandler creates a new change journal aggregation handler
func NewChangeJournalAggregationHandler(storage storagepkg.ObjectStorageProvider) ChangeJournalAggregationHandlerInterface {
	return &ChangeJournalAggregationHandler{
		storage: storage,
		logger:  logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem)),
	}
}

// Execute aggregates change journal entries via the standardized pipeline (INGEST → NORMALIZE → COMMIT → FINALIZE).
func (h *ChangeJournalAggregationHandler) Execute(ctx context.Context, job *ScheduledJob) error {
	ChangeJournalAggregationLog(h.logger).Info(LogEventChangeJournalAggregationStarted).
		JobID(job.ID).
		Log()

	result, err := RunChangeJournalAggregationViaPipeline(ctx, h, job)
	if err != nil {
		errStr := err.Error()
		if strings.Contains(errStr, aggErrHashMismatch) || strings.Contains(errStr, aggErrReadHashFile) {
			ChangeJournalAggregationLog(h.logger).Warn(LogEventChangeJournalAggregationHashMismatchPartialContinue).
				WithFields(jobLogFieldsWithErr(job, err)...).
				Log()
			if result == nil {
				return errfmt.Newf("aggregation failed with hash mismatch, will retry").Wrap(err)
			}
		} else if strings.Contains(errStr, "object already exists") || strings.Contains(errStr, "stale CAS index") {
			ChangeJournalAggregationLog(h.logger).Warn(LogEventChangeJournalAggregationAggregationMetricStaleCASOK).
				WithFields(jobLogFieldsWithErr(job, err)...).
				Log()
			return nil
		}
		ChangeJournalAggregationLog(h.logger).Error(LogEventChangeJournalAggregationAggregationFailed, err).
			JobID(job.ID).
			Log()
		return errfmt.Newf("aggregation failed").Wrap(err)
	}

	if result == nil {
		ChangeJournalAggregationLog(h.logger).Info(LogEventChangeJournalAggregationAggregationCompletedNoEntries).
			JobID(job.ID).
			Log()
		return nil
	}

	ChangeJournalAggregationLog(h.logger).Info(LogEventChangeJournalAggregationAggregationCompleted).
		JobID(job.ID).
		Int("entries_processed", result.EntryCount).
		Int("metrics_created", result.MetricsCreated).
		String("metric_id", result.MetricID).
		Log()
	return nil
}

// AggregationMetricsCleanupHandler cleans up old audit_aggregation_metric objects
type AggregationMetricsCleanupHandler struct {
	storage storagepkg.ObjectStorageProvider
	logger  logging.Logger
}

// NewAggregationMetricsCleanupHandler creates a new aggregation metrics cleanup handler
func NewAggregationMetricsCleanupHandler(storage storagepkg.ObjectStorageProvider) AggregationMetricsCleanupHandlerInterface {
	return &AggregationMetricsCleanupHandler{
		storage: storage,
		logger:  logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem)),
	}
}

// Execute cleans up old aggregation metrics via the pipeline (INGEST → NORMALIZE → FINALIZE).
func (h *AggregationMetricsCleanupHandler) Execute(ctx context.Context, job *ScheduledJob) error {
	return RunAggregationMetricsCleanupViaPipeline(ctx, h, job)
}

type metricsCleanupSpec struct {
	kind             string
	log              func(logging.Logger) *SchedulerLogRoot
	includeKindField bool
	deleteErrFmt     string
	deleteErrWrap    bool
}

func collectMetricIDs(objs []map[string]any) []string {
	metricIDs := make([]string, 0, len(objs))
	for _, obj := range objs {
		if id := objects.GetString(obj, objects.FieldKeyID); id != emptyValue {
			metricIDs = append(metricIDs, id)
		}
	}
	return metricIDs
}

func bulkDeleteOldMetrics(
	ctx context.Context,
	storage storagepkg.ObjectStorageProvider,
	secCtx *pkgctx.SecurityContext,
	metricIDs []string,
) (int, int, error) {
	if fileStorage, ok := storage.(*storagepkg.FileObjectStorage); ok {
		res, err := fileStorage.BulkDeleteOptimized(ctx, secCtx, metricIDs, false, 20)
		if err != nil {
			return 0, 0, err
		}
		return res.SuccessCount, res.FailureCount, nil
	}
	res, err := storage.BulkDelete(ctx, secCtx, metricIDs, false)
	if err != nil {
		return 0, 0, err
	}
	return res.SuccessCount, res.FailureCount, nil
}

func runMetricsCleanupShared(
	ctx context.Context,
	storage storagepkg.ObjectStorageProvider,
	logger logging.Logger,
	secCtx *pkgctx.SecurityContext,
	job *ScheduledJob,
	cutoffTime time.Time,
	spec metricsCleanupSpec,
	queryFailedEvent, noFoundEvent, foundEvent, deleteFailedEvent, cleanedEvent, someFailedEvent string,
) error {
	storageCtx := pkgctx.GetStorageContext()
	filter := storagepkg.ListFilter{
		Kind: spec.kind,
		Filters: map[string]any{
			objects.FieldKeyCreatedAt: map[string]any{
				aggFilterOpLessThan: cutoffTime.Format(time.RFC3339),
			},
		},
		SortBy:  objects.FieldKeyCreatedAt,
		SortAsc: true,
		Limit:   0,
	}

	result, err := storage.List(ctx, secCtx, storageCtx, filter)
	if err != nil {
		entry := spec.log(logger).Error(queryFailedEvent, err).JobID(job.ID)
		if spec.includeKindField {
			entry = entry.MetricKind(spec.kind)
		}
		entry.Log()
		if spec.deleteErrWrap {
			return errfmt.Newf("failed to query old aggregation metrics").Wrap(err)
		}
		return errfmt.Newf("failed to query old metrics").Wrap(err)
	}
	if result == nil || len(result.Objects) == 0 {
		entry := spec.log(logger).Info(noFoundEvent).JobID(job.ID)
		if spec.includeKindField {
			entry = entry.MetricKind(spec.kind)
		}
		entry.String(aggLogKeyCutoff, cutoffTime.Format(time.RFC3339)).Log()
		return nil
	}

	metricIDs := collectMetricIDs(result.Objects)
	foundEntry := spec.log(logger).Info(foundEvent).JobID(job.ID)
	if spec.includeKindField {
		foundEntry = foundEntry.MetricKind(spec.kind)
	}
	foundEntry.MetricsFound(len(metricIDs)).Log()

	successCount, failureCount, delErr := bulkDeleteOldMetrics(ctx, storage, secCtx, metricIDs)
	if delErr != nil {
		entry := spec.log(logger).Error(deleteFailedEvent, delErr).JobID(job.ID)
		if spec.includeKindField {
			entry = entry.MetricKind(spec.kind)
		}
		entry.MetricsFound(len(metricIDs)).Log()
		if spec.deleteErrWrap {
			return errfmt.Newf("failed to delete old aggregation metrics").Wrap(delErr)
		}
		return errfmt.Errorf(spec.deleteErrFmt, delErr)
	}

	cleanedEntry := spec.log(logger).Info(cleanedEvent).JobID(job.ID)
	if spec.includeKindField {
		cleanedEntry = cleanedEntry.MetricKind(spec.kind)
	}
	cleanedEntry.MetricsFound(len(metricIDs)).
		DeletedCount(successCount).
		FailedCount(failureCount).
		Log()

	if failureCount > 0 {
		warnEntry := spec.log(logger).Warn(someFailedEvent).JobID(job.ID)
		if spec.includeKindField {
			warnEntry = warnEntry.MetricKind(spec.kind)
		}
		warnEntry.FailedCount(failureCount).Log()
	}
	return nil
}

// executeAggregationMetricsCleanupCore runs the cleanup logic. Called from RunAggregationMetricsCleanupViaPipeline NORMALIZE stage.
func (h *AggregationMetricsCleanupHandler) executeAggregationMetricsCleanupCore(ctx context.Context, job *ScheduledJob) error {
	AggregationMetricsCleanupLog(h.logger).Info(LogEventAggregationMetricsCleanupStarted).
		JobID(job.ID).
		Log()

	retentionDays := retentionDaysFromJobEnv(job.EnvironmentVariables, DefaultAggregationMetricsCleanupRetentionDays)
	if retentionDays <= 0 {
		AggregationMetricsCleanupLog(h.logger).Info(LogEventAggregationMetricsCleanupRetentionSkipNonPositive).
			JobID(job.ID).
			Log()
		return nil
	}

	cutoffTime := time.Now().UTC().Add(-time.Duration(retentionDays) * 24 * time.Hour)
	AggregationMetricsCleanupLog(h.logger).Info(LogEventAggregationMetricsCleanupCleaningOldMetrics).
		String(aggLogKeyCutoff, cutoffTime.Format(time.RFC3339)).
		Int(aggFieldRetentionDays, retentionDays).
		Log()

	secCtx := pkgctx.NewSystemSecurityContext()
	spec := metricsCleanupSpec{
		kind:          objects.KindAuditAggregationMetric,
		log:           AggregationMetricsCleanupLog,
		deleteErrWrap: true,
	}
	return runMetricsCleanupShared(
		ctx, h.storage, h.logger, secCtx, job, cutoffTime, spec,
		LogEventAggregationMetricsCleanupQueryOldMetricsFailed,
		LogEventAggregationMetricsCleanupNoOldMetricsFound,
		LogEventAggregationMetricsCleanupFoundOldMetrics,
		LogEventAggregationMetricsCleanupDeleteOldMetricsFailed,
		LogEventAggregationMetricsCleanupCleanedUpOldMetrics,
		LogEventAggregationMetricsCleanupSomeMetricsDeleteFailed,
	)
}

// GenericMetricsCleanupHandler cleans up old metric objects of any kind
// The metric kind is specified via job environment variable METRIC_KIND
type GenericMetricsCleanupHandler struct {
	storage storagepkg.ObjectStorageProvider
	logger  logging.Logger
}

// NewGenericMetricsCleanupHandler creates a new generic metrics cleanup handler
func NewGenericMetricsCleanupHandler(storage storagepkg.ObjectStorageProvider) GenericMetricsCleanupHandlerInterface {
	return &GenericMetricsCleanupHandler{
		storage: storage,
		logger:  logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem)),
	}
}

// Execute cleans up old metrics of the specified kind via the pipeline (INGEST → NORMALIZE → FINALIZE).
func (h *GenericMetricsCleanupHandler) Execute(ctx context.Context, job *ScheduledJob) error {
	return RunGenericMetricsCleanupViaPipeline(ctx, h, job)
}

// executeGenericMetricsCleanupCore runs the cleanup logic. Called from RunGenericMetricsCleanupViaPipeline NORMALIZE stage.
func (h *GenericMetricsCleanupHandler) executeGenericMetricsCleanupCore(ctx context.Context, job *ScheduledJob) error {
	metricKind := ""
	if job.EnvironmentVariables != nil {
		if kind, ok := job.EnvironmentVariables[EnvKeyMetricKind]; ok && kind != emptyValue {
			metricKind = kind
		}
	}
	if metricKind == emptyValue {
		err := errfmt.Errorf("%s environment variable is required for generic metrics cleanup", EnvKeyMetricKind)
		GenericMetricsCleanupLog(h.logger).Error(LogEventGenericMetricsCleanupMetricKindEnvNotSet, err).
			JobID(job.ID).
			Log()
		return err
	}

	GenericMetricsCleanupLog(h.logger).Info(LogEventGenericMetricsCleanupStarted).
		JobID(job.ID).
		MetricKind(metricKind).
		Log()

	retentionDays := retentionDaysFromJobEnv(job.EnvironmentVariables, DefaultGenericMetricsCleanupRetentionDays)
	if retentionDays <= 0 {
		GenericMetricsCleanupLog(h.logger).Info(LogEventGenericMetricsCleanupRetentionSkipNonPositive).
			JobID(job.ID).
			MetricKind(metricKind).
			Log()
		return nil
	}

	secCtx := pkgctx.NewSystemSecurityContext()
	metricCount, countErr := h.storage.Count(ctx, secCtx, storagepkg.ListFilter{Kind: metricKind})
	if countErr == nil && metricCount >= MaxAggregationObjectCountPerKind {
		GenericMetricsCleanupLog(h.logger).Warn(LogEventGenericMetricsCleanupObjectCountLimitAggressive).
			JobID(job.ID).
			MetricKind(metricKind).
			Int(aggLogKeyCurrentCount, metricCount).
			Int(aggLogKeyLimit, MaxAggregationObjectCountPerKind).
			Log()
		retentionDays /= 2
		if retentionDays < 1 {
			retentionDays = 1
		}
	}

	cutoffTime := time.Now().UTC().Add(-time.Duration(retentionDays) * 24 * time.Hour)
	GenericMetricsCleanupLog(h.logger).Info(LogEventGenericMetricsCleanupCleaningOldMetrics).
		JobID(job.ID).
		MetricKind(metricKind).
		String(aggLogKeyCutoff, cutoffTime.Format(time.RFC3339)).
		Int(aggFieldRetentionDays, retentionDays).
		Log()

	spec := metricsCleanupSpec{
		kind:             metricKind,
		log:              GenericMetricsCleanupLog,
		includeKindField: true,
		deleteErrFmt:     aggErrFailedDeleteOldMetricsFmt,
	}
	return runMetricsCleanupShared(
		ctx, h.storage, h.logger, secCtx, job, cutoffTime, spec,
		LogEventGenericMetricsCleanupQueryOldMetricsFailed,
		LogEventGenericMetricsCleanupNoOldMetricsFound,
		LogEventGenericMetricsCleanupFoundOldMetrics,
		LogEventGenericMetricsCleanupDeleteOldMetricsFailed,
		LogEventGenericMetricsCleanupCleanedUpOldMetrics,
		LogEventGenericMetricsCleanupSomeMetricsDeleteFailed,
	)
}

// preExecutionHealthCheck performs health checks before aggregation job execution
// Checks for common issues that could cause job failures:
// - Hash mismatches in existing metrics
// - Missing objects referenced in aggregations
// - CAS inconsistencies
func preExecutionHealthCheck(ctx context.Context, storage storagepkg.ObjectStorageProvider, logger logging.Logger, job *ScheduledJob, metricKind string) error {
	secCtx := pkgctx.NewSystemSecurityContext()
	storageCtx := pkgctx.GetStorageContext()

	// Check for existing metrics with potential issues
	// Limit to recent metrics (last 24 hours) to avoid performance impact
	filter := storagepkg.ListFilter{
		Kind: metricKind,
		Filters: map[string]any{
			objects.FieldKeyCreatedAt: map[string]any{
				"$gte": time.Now().UTC().Add(-24 * time.Hour).Format(time.RFC3339),
			},
		},
		Limit: 100, // Limit check to recent metrics
	}

	result, err := storage.List(ctx, secCtx, storageCtx, filter)
	if err != nil {
		// List failure is not critical - log and continue
		aggregationHealthLogRoot(logger, metricKind).Debug(healthLogEventListFailed(metricKind)).
			JobID(job.ID).
			WithError(err).
			MetricKind(metricKind).
			Log()
		return nil // Don't fail job on health check errors
	}
	if result == nil || result.Objects == nil {
		return nil
	}

	// Check a sample of metrics for hash mismatches
	// We don't check all metrics to avoid performance impact
	sampleSize := 10
	if len(result.Objects) < sampleSize {
		sampleSize = len(result.Objects)
	}

	issuesFound := 0
	for i := 0; i < sampleSize; i++ {
		obj := result.Objects[i]
		id := objects.GetString(obj, objects.FieldKeyID)
		if id == emptyValue {
			continue
		}

		// Try to read the object - if it fails with hash mismatch, log it
		_, readErr := storage.Read(ctx, secCtx, id)
		if readErr != nil {
			errStr := readErr.Error()
			if strings.Contains(errStr, aggErrHashMismatch) || strings.Contains(errStr, aggErrReadHashFile) {
				issuesFound++
				aggregationHealthLogRoot(logger, metricKind).Warn(healthLogEventHashMismatchSample(metricKind)).
					JobID(job.ID).
					MetricID(id).
					MetricKind(metricKind).
					Log()
			}
		}
	}

	if issuesFound > 0 {
		aggregationHealthLogRoot(logger, metricKind).Warn(healthLogEventMetricsPotentialIssues(metricKind)).
			JobID(job.ID).
			MetricKind(metricKind).
			Int("issues_found", issuesFound).
			Int("sample_size", sampleSize).
			String("note", "Consider running system check to fix hash mismatches").
			Log()
		// Don't return error - health check is advisory
		// Job will attempt to handle these gracefully
	}

	return nil
}
