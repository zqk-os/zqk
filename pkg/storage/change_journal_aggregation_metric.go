// Extracted from change_journal_aggregation.go (BLI-CEF-STORAGE-DECOMPOSE-001).
package storage

import (
	"context"
	"errors"
	"strings"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
)

func (s *ChangeJournalAggregationService) createAggregationMetricSync(
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	metric map[string]any,
) (string, error) {
	err := s.storage.Create(ctx, secCtx, metric)
	if err != nil {
		if errors.Is(err, ErrObjectExists) || strings.Contains(err.Error(), ConstAuditAlreadyExists) {
			return s.handleExistingChangeJournalMetricConflict(ctx, secCtx, metric, err)
		}
		return "", errfmt.Newf(ConstAuditFailedToCreateAggregationMetric).Wrap(err)
	}

	id, ok := metric[objects.FieldKeyID].(string)
	if !ok {
		return "", errfmt.Errorf(ConstAuditMetricIdNotSetAfterCreation)
	}
	return id, nil
}

func (s *ChangeJournalAggregationService) findExistingChangeJournalMetricIDByWindow(
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	metric map[string]any,
) string {
	return findMetricIDByAggregationWindow(ctx, secCtx, metric, s.findExistingMetricByWindow, s.findExistingMetricByOverlappingWindow)
}

func (s *ChangeJournalAggregationService) handleExistingChangeJournalMetricConflict(
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	metric map[string]any,
	createConflictErr error,
) (string, error) {
	metricID, hasID := metric[objects.FieldKeyID].(string)
	if !hasID || metricID == emptyValue {
		metricID = s.findExistingChangeJournalMetricIDByWindow(ctx, secCtx, metric)
	}
	if metricID == emptyValue {
		return "", errfmt.Errorf(ConstAuditObjectAlreadyExistsButCouldNotLocateExistingMetricForTimeWindowTo,
			metric[objects.FieldKeyAggregationWindowStart], metric[objects.FieldKeyAggregationWindowEnd], createConflictErr)
	}

	updates := buildChangeJournalMetricUpdateMap(metric)
	updateErr := s.storage.Update(ctx, secCtx, metricID, updates)
	if updateErr == nil {
		return metricID, nil
	}

	updateErrStr := updateErr.Error()
	if isStaleChangeJournalMetricUpdateError(updateErrStr) {
		return s.recreateAfterStaleChangeJournalMetricUpdate(ctx, secCtx, metricID, updateErrStr, metric)
	}
	return "", errfmt.Newf(ConstAuditFailedToUpdateExistingAggregationMetric).Wrap(updateErr)
}

func buildChangeJournalMetricUpdateMap(metric map[string]any) map[string]any {
	updates := make(map[string]any)
	for k, v := range metric {
		if k != objects.FieldKeyID &&
			k != objects.FieldKeyCreatedAt && k != objects.FieldKeyCreatedBy &&
			k != objects.FieldKeyUpdatedAt && k != objects.FieldKeyUpdatedBy {
			updates[k] = v
		}
	}
	return updates
}

func isStaleChangeJournalMetricUpdateError(errStr string) bool {
	return strings.Contains(errStr, "hash mismatch") ||
		strings.Contains(errStr, ConstAuditFailedToReadHashFile) ||
		strings.Contains(errStr, ConstAuditNoSuchFileOrDirectory) ||
		strings.Contains(errStr, ConstAuditBlockingIssuesDetected)
}

func (s *ChangeJournalAggregationService) recreateAfterStaleChangeJournalMetricUpdate(
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	metricID, updateErrStr string,
	metric map[string]any,
) (string, error) {
	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
	if strings.Contains(updateErrStr, "hash mismatch") {
		StorageLog(logger).Warn(LogEventStorageMetricInstanceSkipHashMismatch).
			MetricID(metricID).
			String("error", updateErrStr).
			Log()
	} else {
		StorageLog(logger).Warn(LogEventStorageMetricInstanceSkipStaleCASIndex).
			MetricID(metricID).
			String("error", updateErrStr).
			Log()
		s.cleanupStaleChangeJournalMetricCASIndex(logger, metricID)
	}

	delete(metric, objects.FieldKeyID)
	createErr := s.storage.Create(ctx, secCtx, metric)
	if createErr != nil {
		if errors.Is(createErr, ErrObjectExists) || strings.Contains(createErr.Error(), ConstAuditAlreadyExists) {
			if existingID := s.findExistingChangeJournalMetricIDByWindow(ctx, secCtx, metric); existingID != emptyValue {
				return existingID, nil
			}
		}
		return "", errfmt.Newf(ConstAuditFailedToCreateAggregationMetricAfterUpdateFailureStaleCasIndex).Wrap(createErr)
	}
	newID, ok := metric[objects.FieldKeyID].(string)
	if !ok {
		return "", errfmt.Errorf(ConstAuditMetricIdNotSetAfterCreation)
	}
	return newID, nil
}

func (s *ChangeJournalAggregationService) cleanupStaleChangeJournalMetricCASIndex(logger logging.Logger, metricID string) {
	cleanupStaleMetricCASIndexByKind(s.storage, logger, objects.KindAuditAggregationMetric, metricID)
}

// mergeAggregationMetrics merges two aggregation metrics into one
// Combines counts, ID lists, and other aggregations
