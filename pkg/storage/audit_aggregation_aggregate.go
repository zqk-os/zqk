// Extracted from audit_aggregation.go (BLI-CEF-STORAGE-DECOMPOSE-001).
package storage

import (
	"context"
	"path/filepath"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/pipeline"
	"github.com/zqk-os/zqk/pkg/storage/audit"
	"github.com/zqk-os/zqk/pkg/storage/crud"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/validation"
	"github.com/zqk-os/zqk/pkg/when"
)

func (s *AuditAggregationService) AggregateAuditEvents(
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	storageCtx *StorageContext,
	windowStart, windowEnd time.Time,
) (*AuditAggregationResult, error) {
	s.aggregationsTotal.Add(1)
	type aggregateAuditEventsPipelineState struct {
		aggregationMetricAny any
		eventIDs             []string
		err                  error
		result               *AuditAggregationResult
	}

	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
	st := &aggregateAuditEventsPipelineState{}
	pl := pipeline.NewBuilder(pipelineKindAuditAggregationAggregateAuditEvents, logger).
		WithMetricsConfig(pipeline.DefaultMetricsConfig(logger)).
		WithProfile(string(pkgctx.ProfileSystem)).
		AddStage(pipeline.StageIngest, func(pctx *pipeline.Context, payload any) (any, error) {
			metricAny, eventIDs, emptyRes, err := s.aggregateAuditEventsIngest(ctx, secCtx, storageCtx, windowStart, windowEnd)
			if err != nil {
				st.err = err
			} else {
				st.aggregationMetricAny = metricAny
				st.eventIDs = eventIDs
				st.result = emptyRes
			}
			return st, nil
		}).
		AddStage(pipeline.StageCommit, func(pctx *pipeline.Context, payload any) (any, error) {
			if stateErr := st.err; stateErr != nil || st.result != nil {
				logging.LogSwallowedError(stateErr)
				return st, nil
			}
			res, err := s.commitAuditAggregation(ctx, secCtx, windowStart, windowEnd, st.aggregationMetricAny, st.eventIDs)
			if err != nil {
				st.err = err
			} else {
				st.result = res
			}
			return st, nil
		}).
		AddStage(pipeline.StageFinalize, func(pctx *pipeline.Context, payload any) (any, error) {
			return st, nil
		}).
		Build()

	_, runErr := pl.Run(&pipeline.Context{Ctx: ctx, Outcome: make(map[string]any)}, st)
	if runErr != nil {
		return nil, runErr
	}
	if st.result == nil {
		return nil, st.err
	}
	s.eventsAggregatedTotal.Add(int64(st.result.EventCount))
	return st.result, st.err
}

func (s *AuditAggregationService) ensureAuditEventCASIndexPopulated(ctx context.Context) {
	fileStorage, ok := s.storage.(*FileObjectStorage)
	if !ok || !fileStorage.usesContentAddressableStorage(MetricKindAuditEvent) {
		return
	}
	cas, err := fileStorage.getContentAddressableStorage(MetricKindAuditEvent)
	if err != nil || cas == nil {
		return
	}
	ids, errList := cas.ListIDs()
	if errList != nil {
		StorageLog(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).Warn(LogMsgAuditAggregation).WithError(errList).Log()
	}
	if audit.IndexEmpty(ids) {
		if errEnsure := fileStorage.EnsureCASIndexPopulatedFromScan(ctx, MetricKindAuditEvent); errEnsure != nil {
			StorageLog(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).Warn(LogMsgCasIndexPopulated).WithError(errEnsure).Log()
		}
	}
}

func (s *AuditAggregationService) aggregateAuditEventsIngest(
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	storageCtx *StorageContext,
	windowStart, windowEnd time.Time,
) (any, []string, *AuditAggregationResult, error) {
	kindMapper := objects.GetGlobalKindMapper()
	if err := kindMapper.Initialize(); err != nil {
		return nil, nil, nil, errfmt.Newf(ErrMsgInitKindMapper).Wrap(err)
	}

	// Ensure audit_event CAS index is populated before first batch so the first List() returns results.
	s.ensureAuditEventCASIndexPopulated(ctx)

	batchProcessor := NewBatchProcessor(s.batchSize)
	queryFilters := audit.WindowStatusFilters(windowStart, windowEnd)
	queryBuilder := NewBatchQueryBuilder(s.storage, secCtx, storageCtx, MetricKindAuditEvent).
		WithFilters(queryFilters).
		WithSort(objects.FieldKeyCreatedAt, true)
	queryFunc := queryBuilder.BuildQueryFunc(ctx)

	processFunc := func(batch []map[string]any) (any, []string, error) {
		metric, eventIDs, err := s.aggregateEvents(ctx, secCtx, batch, windowStart, windowEnd)
		if err != nil {
			return nil, nil, err
		}
		return metric, eventIDs, nil
	}

	mergeFunc := func(firstResult, secondResult any) (any, error) {
		merged, ok := audit.MergeAnyMetrics(PrefixAudit, SeparatorRange, firstResult, secondResult)
		if !ok {
			return nil, errfmt.Errorf(ErrMsgInvalidMetricMerge)
		}
		return merged, nil
	}

	aggregationMetricAny, eventIDs, err := batchProcessor.ProcessInBatches(ctx, queryFunc, processFunc, mergeFunc)
	if err != nil {
		return nil, nil, nil, errfmt.Newf(ErrMsgProcessEventsBatch).Wrap(err)
	}
	if aggregationMetricAny == nil {
		return nil, eventIDs, audit.EmptyAggregationResult(), nil
	}
	return aggregationMetricAny, eventIDs, nil, nil
}

func (s *AuditAggregationService) resolveAuditAggregationIDValidator() (*validation.IDValidator, error) {
	var projectRoot string
	if fileStorage, ok := s.storage.(*FileObjectStorage); ok {
		projectRoot = fileStorage.GetProjectRoot()
	}

	var idValidator *validation.IDValidator
	when.When(func() bool { return projectRoot != emptyValue }).Then(func() {
		specsDir := filepath.Join(projectRoot, paths.ProcessInternalObjectSpecsDir)
		_, err := fileutil.Stat(specsDir)
		when.When(func() bool { return err == nil }).Then(func() {
			idValidator = validation.NewIDValidator(specsDir)
		}).OrElse(func() {
			idValidator = validation.NewIDValidator(emptyValue)
		}).Run()
	}).OrElse(func() {
		idValidator = validation.GetIDValidator()
	}).Run()

	if err := idValidator.ReloadPatterns(); err != nil {
		return nil, errfmt.Newf(ErrMsgLoadIDPatterns).Wrap(err)
	}
	if len(idValidator.GetValidPrefixes(MetricKindAuditAggregation)) == 0 {
		return nil, errfmt.Errorf(ErrMsgIDPatternNotFound)
	}
	return idValidator, nil
}

func (s *AuditAggregationService) commitAuditAggregation(
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	windowStart, windowEnd time.Time,
	aggMetricAny any,
	eventIDs []string,
) (*AuditAggregationResult, error) {
	aggregationMetric, ok := audit.AsMetricMap(aggMetricAny)
	if !ok {
		return nil, errfmt.Errorf(ErrMsgInvalidAggMetric)
	}
	if _, err := s.resolveAuditAggregationIDValidator(); err != nil {
		return nil, err
	}
	if ctx != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			logging.LogSwallowedError(ctxErr)
			return nil, ctxErr
		}
	}

	metricID, err := s.createAggregationMetric(ctx, secCtx, aggregationMetric)
	if err != nil {
		return nil, errfmt.Newf(ErrMsgCreateAggMetric).Wrap(err)
	}
	if ctx != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			logging.LogSwallowedError(ctxErr)
			return nil, ctxErr
		}
	}

	updatedCount := s.markEventsAggregatedBestEffort(ctx, secCtx, eventIDs)
	return audit.CompletedAggregationResult(metricID, eventIDs, updatedCount, windowStart, windowEnd), nil
}

func (s *AuditAggregationService) markEventsAggregatedBestEffort(
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	eventIDs []string,
) int {
	updatedCount, err := s.markEventsAsAggregated(ctx, secCtx, eventIDs)
	if err != nil {
		// Log error but don't fail - metric was created/updated successfully.
		logging.LogSwallowedError(err)
	}
	return updatedCount
}

// FoldEventsIntoExistingMetric merges late-arriving audit_event records into an
// existing audit_aggregation_metric without creating an overlapping metric window,
// then marks those events as archived.
func (s *AuditAggregationService) FoldEventsIntoExistingMetric(
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	existingMetric map[string]any,
	events []map[string]any,
) (*AuditAggregationResult, error) {
	if len(events) == 0 || existingMetric == nil {
		return nil, nil
	}
	existingID := objects.GetString(existingMetric, objects.FieldKeyID)
	if existingID == emptyValue {
		return nil, errfmt.Errorf("existing audit_aggregation_metric missing id")
	}
	if full, readErr := s.storage.Read(ctx, secCtx, existingID); readErr == nil && full != nil {
		existingMetric = full
	}
	windowStart, err1 := crud.ParseTimestampForFilter(existingMetric[objects.FieldKeyAggregationWindowStart])
	windowEnd, err2 := crud.ParseTimestampForFilter(existingMetric[objects.FieldKeyAggregationWindowEnd])
	if err1 != nil || err2 != nil {
		return nil, errfmt.Errorf("existing audit_aggregation_metric %s has invalid window bounds", existingID)
	}

	deltaMetric, eventIDs, err := s.aggregateEvents(ctx, secCtx, events, windowStart, windowEnd)
	if err != nil {
		return nil, err
	}
	merged := audit.MergeMetrics(PrefixAudit, SeparatorRange, existingMetric, deltaMetric)
	updates := audit.MetricUpdateFields(merged, "", "")
	updateCtx := pkgctx.WithLifecycleBreakGlass(WithSkipWriteBehind(ctx), "audit_aggregation late-arriving event fold")
	if err := s.metrics().Update(updateCtx, secCtx, existingID, updates); err != nil {
		return nil, errfmt.Errorf(ErrMsgUpdateAggMetricWin, windowStart.Format(time.RFC3339), windowEnd.Format(time.RFC3339), err)
	}

	updatedCount := s.markEventsAggregatedBestEffort(ctx, secCtx, eventIDs)
	s.eventsAggregatedTotal.Add(int64(len(events)))
	return audit.CompletedAggregationResult(existingID, eventIDs, updatedCount, windowStart, windowEnd), nil
}

// queryAuditEventsInWindow queries audit events within a time window
// Works with both file and graph backends
// Deprecated: This function is kept for backward compatibility but is no longer used internally.
// The aggregation service now uses BatchProcessor with BatchQueryBuilder.
