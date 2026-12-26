// Extracted from audit_aggregation_helpers.go (BLI-CEF-STORAGE-DECOMPOSE-001).
package storage

import (
	"context"
	"strings"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage/audit"
	"github.com/zqk-os/zqk/pkg/when"
	"github.com/zqk-os/zqk/pkg/zqktime"
)

func (s *AuditAggregationService) createAggregationMetricSync(
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	metric map[string]any,
) (string, error) {
	// Enforce per-source, per-window uniqueness before attempting creation:
	// - If an exact window match exists for this source, update that metric (upsert-by-window).
	// - If any overlapping window exists for this source with a different window, reject to avoid double-aggregation.
	windowStart, _ := metric[objects.FieldKeyAggregationWindowStart].(string)
	windowEnd, _ := metric[objects.FieldKeyAggregationWindowEnd].(string)
	source, _ := metric[objects.FieldKeySource].(string)
	if windowStart != emptyValue && windowEnd != emptyValue && source != emptyValue {
		existing, err := s.findExistingMetricByWindow(ctx, secCtx, windowStart, windowEnd)
		if err == nil && existing != nil {
			existingID, _ := existing[objects.FieldKeyID].(string)
			if existingID != emptyValue {
				updates := audit.MetricUpdateFields(metric, zqktime.NowRFC3339UTC(), pkgctx.SystemAccountID)
				if err := s.metrics().Update(ctx, secCtx, existingID, updates); err != nil {
					return "", errfmt.Errorf(ErrMsgUpdateAggMetricWin, windowStart, windowEnd, err)
				}
				return existingID, nil
			}
		}

		// If a different metric overlaps this window for the same source, reject to avoid double-aggregation.
		overlappingID := s.findExistingMetricByOverlappingWindow(ctx, secCtx, windowStart, windowEnd)
		if overlappingID != emptyValue {
			return "", errfmt.Errorf(ErrMsgOverlapAggMetric, source, overlappingID, windowStart, windowEnd)
		}
	}

	// Try to create the metric
	err := s.metrics().Create(ctx, secCtx, metric)
	if err != nil {
		if err == ErrObjectExists || strings.Contains(err.Error(), ErrMsgAlreadyExists) {
			return s.handleExistingAggregationMetricOnCreateConflict(ctx, secCtx, metric, err)
		}
		return "", err
	}

	// Return the ID that was generated
	id, ok := metric[objects.FieldKeyID].(string)
	if !ok {
		return "", errfmt.Errorf(ErrMsgMetricIDNotSet)
	}

	return id, nil
}

func (s *AuditAggregationService) findExistingMetricIDByWindow(
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	metric map[string]any,
) string {
	return findMetricIDByAggregationWindow(ctx, secCtx, metric, s.findExistingMetricByWindow, s.findExistingMetricByOverlappingWindow)
}

func findMetricIDByAggregationWindow(
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	metric map[string]any,
	findExact func(context.Context, *pkgctx.SecurityContext, string, string) (map[string]any, error),
	findOverlapping func(context.Context, *pkgctx.SecurityContext, string, string) string,
) string {
	windowStart, _ := metric[objects.FieldKeyAggregationWindowStart].(string)
	windowEnd, _ := metric[objects.FieldKeyAggregationWindowEnd].(string)
	if windowStart == emptyValue || windowEnd == emptyValue {
		return emptyValue
	}
	existingMetric, findErr := findExact(ctx, secCtx, windowStart, windowEnd)
	if findErr == nil && existingMetric != nil {
		if id := objects.GetString(existingMetric, objects.FieldKeyID); id != emptyValue {
			return id
		}
	}
	return findOverlapping(ctx, secCtx, windowStart, windowEnd)
}

func (s *AuditAggregationService) handleExistingAggregationMetricOnCreateConflict(
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	metric map[string]any,
	createConflictErr error,
) (string, error) {
	metricID, hasID := metric[objects.FieldKeyID].(string)
	if !hasID || metricID == emptyValue {
		metricID = s.findExistingMetricIDByWindow(ctx, secCtx, metric)
	}
	if metricID == emptyValue {
		return "", errfmt.Errorf(ErrMsgLocateAggMetric,
			metric[objects.FieldKeyAggregationWindowStart], metric[objects.FieldKeyAggregationWindowEnd], createConflictErr)
	}

	updates := audit.MetricUpdateFields(metric, zqktime.NowRFC3339UTC(), pkgctx.SystemAccountID)
	updateErr := s.metrics().Update(ctx, secCtx, metricID, updates)
	if updateErr == nil {
		return metricID, nil
	}

	updateErrStr := updateErr.Error()
	if isStaleAuditMetricUpdateError(updateErrStr) {
		return s.recreateAfterStaleAuditMetricUpdate(ctx, secCtx, metricID, updateErrStr, metric)
	}
	return "", errfmt.Newf(ErrMsgUpdateAggMetric).Wrap(updateErr)
}

func isStaleAuditMetricUpdateError(errStr string) bool {
	return strings.Contains(errStr, "hash mismatch") ||
		strings.Contains(errStr, ErrMsgReadHashFile) ||
		strings.Contains(errStr, ErrMsgNoExist) ||
		strings.Contains(errStr, ErrMsgBlockingIssues)
}

func (s *AuditAggregationService) recreateAfterStaleAuditMetricUpdate(
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	metricID, updateErrStr string,
	metric map[string]any,
) (string, error) {
	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
	when.When(func() bool { return strings.Contains(updateErrStr, "hash mismatch") }).Then(func() {
		StorageLog(logger).Warn(LogEventStorageMetricInstanceSkipHashMismatch).
			MetricID(metricID).
			String("error", updateErrStr).
			Log()
	}).OrElse(func() {
		StorageLog(logger).Warn(LogEventStorageMetricInstanceSkipStaleCASIndex).
			MetricID(metricID).
			String("error", updateErrStr).
			Log()
		s.cleanupStaleAuditMetricCASIndex(logger, metricID)
	}).Run()

	delete(metric, objects.FieldKeyID)
	createErr := s.metrics().Create(ctx, secCtx, metric)
	if createErr != nil {
		if createErr == ErrObjectExists || strings.Contains(createErr.Error(), ErrMsgAlreadyExists) {
			if existingID := s.findExistingMetricIDByWindow(ctx, secCtx, metric); existingID != emptyValue {
				return existingID, nil
			}
		}
		return "", errfmt.Newf(NoteStaleAggMetric).Wrap(createErr)
	}
	newID, ok := metric[objects.FieldKeyID].(string)
	if !ok {
		return "", errfmt.Errorf(ErrMsgMetricIDNotSet)
	}
	return newID, nil
}

func (s *AuditAggregationService) cleanupStaleAuditMetricCASIndex(logger logging.Logger, metricID string) {
	cleanupStaleMetricCASIndexByKind(s.storage, logger, MetricKindAuditAggregation, metricID)
}

func cleanupStaleMetricCASIndexByKind(storageProvider ObjectStorageProvider, logger logging.Logger, kind, metricID string) {
	fileStorage, ok := storageProvider.(*FileObjectStorage)
	if !ok {
		return
	}
	cas, casErr := fileStorage.getContentAddressableStorage(kind)
	if casErr != nil {
		return
	}
	casDeleteErr := cas.Delete(metricID)
	if casDeleteErr == nil {
		updateReverseReferenceIndexOnDelete(metricID)
		return
	}
	if !strings.Contains(casDeleteErr.Error(), ErrMsgObjectNotFound) {
		StorageLog(logger).Warn(LogEventStorageMetricInstanceCleanupStaleCASFailed).
			MetricID(metricID).
			WithError(casDeleteErr).
			Log()
	}
}

// mergeAggregationMetrics merges two aggregation metrics into one
// Combines counts, ID lists, and other aggregations
