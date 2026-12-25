// Package scheduler: pipeline-based change journal aggregation.
// See docs/architecture/data-pipeline-lifecycle.md and data-pipeline-pilot-selection.md.
// Third client flow migrated to the pipeline (after autofix_batch, scheduler_events_aggregation).

package scheduler

import (
	"context"
	"strconv"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/nildecode"
	"github.com/zqk-os/zqk/pkg/pipeline"
	storagepkg "github.com/zqk-os/zqk/pkg/storage"
)

const pipelineKindChangeJournalAgg = "change_journal_aggregation"

// changeJournalAggPayload carries job config and aggregation result through INGEST → NORMALIZE → COMMIT → FINALIZE.
type changeJournalAggPayload struct {
	Job                 *ScheduledJob
	BatchSize           int
	WindowStart         time.Time
	WindowEnd           time.Time
	DeleteAfterDuration time.Duration
	Service             *storagepkg.ChangeJournalAggregationService
	SecCtx              *pkgctx.SecurityContext
	StorageCtx          *pkgctx.StorageContext
	Result              *storagepkg.ChangeJournalAggregationResult
}

func parseChangeJournalAggConfig(job *ScheduledJob) (batchSize int, windowDuration, deleteAfterDuration time.Duration) {
	batchSize = storagepkg.DefaultBatchSize
	windowDuration = 7 * 24 * time.Hour
	deleteAfterDuration = 30 * 24 * time.Hour
	if job == nil || job.EnvironmentVariables == nil {
		return batchSize, windowDuration, deleteAfterDuration
	}
	if s, ok := job.EnvironmentVariables[EnvKeyBatchSize]; ok && s != emptyValue {
		if n, err := strconv.Atoi(s); err == nil && n > 0 {
			batchSize = n
		}
	}
	if s, ok := job.EnvironmentVariables[EnvKeyAggregationWindow]; ok && s != emptyValue {
		// Strict ParseDuration only: bare numbers are not interpreted as hours (ambiguous).
		if d, err := time.ParseDuration(s); err == nil {
			windowDuration = d
		}
	}
	retentionStr := job.EnvironmentVariables[EnvKeyRetentionDuration]
	if retentionStr == emptyValue {
		retentionStr = job.EnvironmentVariables[EnvKeyDeleteAfterDays]
	}
	if retentionStr != emptyValue {
		if d, ok := parseDurationOrHoursSuffix(retentionStr); ok {
			deleteAfterDuration = d
		}
	}
	return batchSize, windowDuration, deleteAfterDuration
}

func ingestChangeJournalAggStage(pctx *pipeline.Context, payload any, h *ChangeJournalAggregationHandler) (any, error) {
	in, ok := decodeScheduledJobPayload(payload, func(p *changeJournalAggPayload) *ScheduledJob { return p.Job })
	if !ok {
		return nil, errfmt.Errorf("INGEST expected *changeJournalAggPayload with Job, got %T", payload)
	}
	batchSize, windowDuration, deleteAfterDuration := parseChangeJournalAggConfig(in.Job)
	windowEnd := time.Now().UTC()
	windowStart := windowEnd.Add(-windowDuration)
	in.BatchSize = batchSize
	in.WindowStart = windowStart
	in.WindowEnd = windowEnd
	in.DeleteAfterDuration = deleteAfterDuration
	in.Service = storagepkg.NewChangeJournalAggregationServiceWithBatchSize(h.storage, batchSize)
	in.SecCtx = pkgctx.NewSystemSecurityContext()
	in.StorageCtx = pkgctx.GetStorageContext()
	if pctx.Outcome != nil {
		pctx.Outcome[pipeline.OutcomeKeyIngestJobID] = in.Job.ID
		pctx.Outcome[pipeline.OutcomeKeyIngestWindowStart] = windowStart.Format(time.RFC3339)
		pctx.Outcome[pipeline.OutcomeKeyIngestWindowEnd] = windowEnd.Format(time.RFC3339)
	}
	return payload, nil
}

func normalizeChangeJournalAggStage(ctx context.Context, pctx *pipeline.Context, payload any, h *ChangeJournalAggregationHandler, logger logging.Logger) (any, error) {
	in, ok := nildecode.DecodeNonNilPayload[*changeJournalAggPayload](payload)
	if !ok {
		return nil, errfmt.Errorf("NORMALIZE expected *changeJournalAggPayload, got %T", payload)
	}
	if err := h.preExecutionHealthCheck(ctx, in.Job, "change_journal_aggregation_metric"); err != nil {
		ChangeJournalAggregationPipelineLog(logger).Warn(LogEventChangeJournalPipelinePreExecHealthFailed).
			WithFields(jobLogFieldsWithErr(in.Job, err)...).
			Log()
	}
	metricCount, countErr := h.storage.Count(ctx, in.SecCtx, storagepkg.ListFilter{Kind: "change_journal_aggregation_metric"})
	if countErr == nil && metricCount >= MaxAggregationObjectCountPerKind {
		ChangeJournalAggregationPipelineLog(logger).Warn(LogEventChangeJournalPipelineObjectCountAggressiveCleanup).
			JobID(in.Job.ID).
			Int("current_count", metricCount).
			Int("limit", MaxAggregationObjectCountPerKind).
			Log()
		cutoff := time.Now().UTC().Add(-(in.DeleteAfterDuration / 2))
		if oldIDs, qErr := in.Service.QueryOldAggregatedEntries(ctx, in.SecCtx, in.StorageCtx, cutoff); qErr == nil && len(oldIDs) > 0 {
			deleted, err := in.Service.CleanupAggregatedEntries(ctx, in.SecCtx, oldIDs, false)
			if err != nil {
				ChangeJournalAggregationPipelineLog(logger).Warn(LogEventChangeJournalPipelineCleanupFailed).
					JobID(in.Job.ID).
					WithError(err).
					Log()
			}
			ChangeJournalAggregationPipelineLog(logger).Info(LogEventChangeJournalPipelineAggressiveCleanupCompleted).
				JobID(in.Job.ID).
				Int("deleted_count", deleted).
				Log()
		}
	}
	result, err := in.Service.AggregateChangeJournalEntries(ctx, in.SecCtx, in.StorageCtx, in.WindowStart, in.WindowEnd)
	if err != nil {
		return nil, err
	}
	in.Result = result
	if pctx.Outcome != nil {
		if result != nil {
			pctx.Outcome[pipeline.OutcomeKeyNormalizeEntryCount] = result.EntryCount
			pctx.Outcome[pipeline.OutcomeKeyNormalizeMetricsCreated] = result.MetricsCreated
			pctx.Outcome[pipeline.OutcomeKeyNormalizeMetricID] = result.MetricID
		} else {
			pctx.Outcome[pipeline.OutcomeKeyNormalizeEntryCount] = 0
		}
	}
	return in, nil
}

func cleanupChangeJournalEntryIDs(ctx context.Context, in *changeJournalAggPayload, ids []string, logger logging.Logger) {
	if len(ids) == 0 {
		return
	}
	if _, err := in.Service.CleanupAggregatedEntries(ctx, in.SecCtx, ids, false); err != nil {
		ChangeJournalAggregationPipelineLog(logger).Warn(LogEventChangeJournalPipelineCleanupFailed).
			JobID(in.Job.ID).
			WithError(err).
			Log()
	}
}

func commitChangeJournalAggStage(ctx context.Context, pctx *pipeline.Context, payload any, logger logging.Logger) (any, error) {
	in, ok := nildecode.DecodeNonNilPayload[*changeJournalAggPayload](payload)
	if !ok {
		return nil, errfmt.Errorf("COMMIT expected *changeJournalAggPayload, got %T", payload)
	}
	if in.Result != nil && len(in.Result.EntriesProcessed) > 0 && in.Job.EnvironmentVariables != nil {
		if s, ok := in.Job.EnvironmentVariables[EnvKeyDeleteEnabled]; ok && s == "true" {
			cleanupChangeJournalEntryIDs(ctx, in, in.Result.EntriesProcessed, logger)
		}
	}
	if in.DeleteAfterDuration > 0 {
		cutoff := time.Now().UTC().Add(-in.DeleteAfterDuration)
		if oldIDs, err := in.Service.QueryOldAggregatedEntries(ctx, in.SecCtx, in.StorageCtx, cutoff); err == nil {
			cleanupChangeJournalEntryIDs(ctx, in, oldIDs, logger)
		}
	}
	if pctx.Outcome != nil {
		pctx.Outcome[pipeline.OutcomeKeyCommitDone] = true
	}
	return in, nil
}

func finalizeChangeJournalAggStage(pctx *pipeline.Context, payload any) (any, error) {
	in, ok := nildecode.DecodeNonNilPayload[*changeJournalAggPayload](payload)
	if !ok {
		return payload, nil
	}
	if pctx.Outcome != nil && in.Result != nil {
		pctx.Outcome[pipeline.OutcomeKeyFinalizeEntryCount] = in.Result.EntryCount
		pctx.Outcome[pipeline.OutcomeKeyFinalizeMetricID] = in.Result.MetricID
	}
	return payload, nil
}

// RunChangeJournalAggregationViaPipeline runs change journal aggregation through the standardized pipeline
// (INGEST → NORMALIZE → COMMIT → FINALIZE). Returns the aggregation result and any error.
// Caller is responsible for error handling (e.g. hash mismatch vs fatal).
func RunChangeJournalAggregationViaPipeline(
	ctx context.Context,
	h *ChangeJournalAggregationHandler,
	job *ScheduledJob,
) (*storagepkg.ChangeJournalAggregationResult, error) {
	if h == nil || job == nil {
		return nil, errfmt.Errorf("change journal aggregation: handler and job required")
	}
	logger := h.logger
	if logger == nil {
		logger = logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
	}

	pl := pipeline.NewBuilder(pipelineKindChangeJournalAgg, logger).
		WithMetricsConfig(pipeline.DefaultMetricsConfig(logger)).
		WithProfile(string(pkgctx.ProfileSystem)).
		AddStage("INGEST", func(pctx *pipeline.Context, payload any) (any, error) {
			return ingestChangeJournalAggStage(pctx, payload, h)
		}).
		AddStage("NORMALIZE", func(pctx *pipeline.Context, payload any) (any, error) {
			return normalizeChangeJournalAggStage(ctx, pctx, payload, h, logger)
		}).
		AddStage("COMMIT", func(pctx *pipeline.Context, payload any) (any, error) {
			return commitChangeJournalAggStage(ctx, pctx, payload, logger)
		}).
		AddStage("FINALIZE", finalizeChangeJournalAggStage).
		Build()

	initial := &changeJournalAggPayload{Job: job}
	pctx := &pipeline.Context{Ctx: ctx, Outcome: make(map[string]any)}
	if _, err := pl.Run(pctx, initial); err != nil {
		return initial.Result, err
	}
	return initial.Result, nil
}
