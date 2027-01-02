package scheduler

import (
	"context"
	"fmt"
	"time"

	caspkg "github.com/zqk-os/zqk/pkg/storage/cas"

	"github.com/zqk-os/zqk/pkg/concurrency"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	storagepkg "github.com/zqk-os/zqk/pkg/storage"
)

// isHighVolumeKind returns true for kinds that use the high-volume event cache / OldestIDs
// fast path for retention max_count. Single source: high_volume_kinds.yaml via
// storage.IsHighVolumeKindForCache (stream and cas entries). See HIGH_VOLUME_EVENT_INDEXES.md.
func isHighVolumeKind(kind string) bool {
	return storagepkg.IsHighVolumeKindForCache(kind)
}

// skipArchiveForOldestIDsPath is true when archive BulkUpdate would fight the OldestIDs
// cleanup/enforce path (empty protect_statuses on HV kinds). TRACK
func skipArchiveForOldestIDsPath(kind string, protectStatuses []string) bool {
	return isHighVolumeKind(kind) && len(protectStatuses) == 0
}

func (h *RetentionToleranceHandler) bulkDeleteRetentionBatch(
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	jobID, kind string,
	batch []string,
	skipProtect bool,
	bulkDeleteWorkers int,
	errEvent string,
) (int, bool) {
	if fileStorage, ok := h.storage.(*storagepkg.FileObjectStorage); ok {
		optRes, delErr := fileStorage.BulkDeleteOptimized(ctx, secCtx, batch, skipProtect, bulkDeleteWorkers)
		if delErr != nil {
			RetentionToleranceLog(h.logger).Warn(errEvent).
				WithFields(append(jobLogFieldsByIDAndErr(jobID, delErr), logging.String("kind", kind))...).
				Log()
			return 0, false
		}
		return optRes.SuccessCount, true
	}
	bulkRes, delErr := h.storage.BulkDelete(ctx, secCtx, batch, skipProtect)
	if delErr != nil {
		RetentionToleranceLog(h.logger).Warn(errEvent).
			WithFields(append(jobLogFieldsByIDAndErr(jobID, delErr), logging.String("kind", kind))...).
			Log()
		return 0, false
	}
	return bulkRes.SuccessCount, true
}

func (h *RetentionToleranceHandler) deleteMaxCountIDBatches(
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	jobID, kind string,
	idsToDelete []string,
	toDelete, batchSize, bulkDeleteWorkers int,
	skipProtect bool,
	errEvent string,
) int {
	var totalDeleted int
	interrupt := concurrency.NewInterruptChecker(concurrency.DefaultInterruptCheckFrequency)
	for i := 0; i < len(idsToDelete) && totalDeleted < toDelete; i += batchSize {
		if err := interrupt.Check(ctx); err != nil {
			break
		}
		end := i + batchSize
		if end > len(idsToDelete) {
			end = len(idsToDelete)
		}
		if totalDeleted+(end-i) > toDelete {
			end = i + (toDelete - totalDeleted)
		}
		batch := idsToDelete[i:end]
		if len(batch) == 0 {
			break
		}
		h.emitProgress(fmt.Sprintf("Enforcing max_count %s: batch %d/%d (deleted: %d/%d)...", kind, (i/batchSize)+1, (len(idsToDelete)+batchSize-1)/batchSize, totalDeleted, toDelete))
		n, ok := h.bulkDeleteRetentionBatch(ctx, secCtx, jobID, kind, batch, skipProtect, bulkDeleteWorkers, errEvent)
		if !ok {
			break
		}
		totalDeleted += n
		storagepkg.InvalidateListCacheForKind(kind)
		if n == 0 && totalDeleted == 0 {
			break
		}
	}
	return totalDeleted
}

func (h *RetentionToleranceHandler) lookupOldestIDsNoProtect(jobID, kind string, toDelete int) []string {
	// Prefer stream registry for stream-backed kinds (CAS/HV often miss or under-count them).
	if storagepkg.StreamStorageEnabledForKind(kind) && h.projectRoot != emptyValue {
		if ids := storagepkg.OldestStreamIDsFromPersistentRegistry(h.projectRoot, kind, toDelete); len(ids) > 0 {
			RetentionToleranceLog(h.logger).Info(LogEventRetentionToleranceUsingStreamRegistryOldestIDsForMaxCount).
				JobID(jobID).
				Kind(kind).
				CandidateCount(len(ids)).
				Log()
			return ids
		}
	}
	if fileStorage, ok := h.storage.(*storagepkg.FileObjectStorage); ok {
		if cas, casErr := fileStorage.GetContentAddressableStorage(kind); casErr == nil && cas != nil {
			if idx := cas.GetIndex(); idx != nil {
				if ids := idx.OldestIDs(toDelete); len(ids) > 0 {
					RetentionToleranceLog(h.logger).Info(LogEventRetentionToleranceUsingCASOldestIDsForMaxCount).
						JobID(jobID).
						Kind(kind).
						CandidateCount(len(ids)).
						Log()
					return ids
				}
			}
		}
	}
	if cache := storagepkg.GetGlobalHighVolumeEventCache(); cache != nil && cache.IsPopulatedForProject(h.projectRoot) {
		if ids := cache.QueryOldestByKind(kind, toDelete); len(ids) > 0 {
			RetentionToleranceLog(h.logger).Info(LogEventRetentionToleranceUsingHVCacheForMaxCount).
				JobID(jobID).
				Kind(kind).
				CandidateCount(len(ids)).
				Log()
			return ids
		}
	}
	return nil
}

// enforceMaxCountHVWithIDs filters audit_event candidates by aggregation coverage,
// deletes batches up to toDelete, and invalidates/logs on progress.
func (h *RetentionToleranceHandler) enforceMaxCountHVWithIDs(
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	jobID, kind string,
	idsToDelete []string,
	toDelete, batchSize, bulkDeleteWorkers, maxCount int,
	skipProtect bool,
	candidateEvent, errEvent, successEvent string,
) (totalDeleted int, handled bool) {
	if len(idsToDelete) == 0 {
		return 0, false
	}
	if kind == objects.KindAuditEvent {
		coverage, ok := loadAuditAggregationCoverage(ctx, h.storage, secCtx, nil)
		if !ok || len(coverage) == 0 {
			return 0, true
		}
		idsToDelete = coverage.filterIDs(ctx, h.storage, secCtx, idsToDelete)
		if len(idsToDelete) == 0 {
			return 0, true
		}
	}
	if candidateEvent != emptyValue {
		RetentionToleranceLog(h.logger).Info(candidateEvent).
			JobID(jobID).
			Kind(kind).
			CandidateCount(len(idsToDelete)).
			Log()
	}
	totalDeleted = h.deleteMaxCountIDBatches(
		ctx, secCtx, jobID, kind, idsToDelete, toDelete, batchSize, bulkDeleteWorkers,
		skipProtect, errEvent,
	)
	if totalDeleted > 0 {
		if cache := storagepkg.GetGlobalHighVolumeEventCache(); cache != nil {
			cache.InvalidateForProject(h.projectRoot)
		}
		RetentionToleranceLog(h.logger).Info(successEvent).
			JobID(jobID).
			Kind(kind).
			Deleted(totalDeleted).
			MaxCount(maxCount).
			Log()
		return totalDeleted, true
	}
	return 0, false
}

// enforceMaxCountViaHVNoProtect uses CAS OldestIDs or high-volume cache when protect_statuses is empty.
// Returns handled=true when this path completed enforcement (caller should return totalDeleted, nil).
func (h *RetentionToleranceHandler) enforceMaxCountViaHVNoProtect(
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	jobID, kind string,
	toDelete, batchSize int,
	bulkDeleteWorkers, maxCount int,
) (totalDeleted int, handled bool) {
	idsToDelete := h.lookupOldestIDsNoProtect(jobID, kind, toDelete)
	return h.enforceMaxCountHVWithIDs(
		ctx, secCtx, jobID, kind, idsToDelete,
		toDelete, batchSize, bulkDeleteWorkers, maxCount,
		true,
		emptyValue,
		LogEventRetentionToleranceBulkDeleteMaxCountPathFailed,
		LogEventRetentionToleranceEnforcedMaxCountDeletedOldestObjects,
	)
}

// enforceMaxCountViaHVWithProtect uses the high-volume cache excluding protect_statuses when populated.
// Returns handled=true when this path completed enforcement.
func (h *RetentionToleranceHandler) enforceMaxCountViaHVWithProtect(
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	jobID, kind string,
	toDelete, batchSize int,
	bulkDeleteWorkers, maxCount int,
	protectStatuses []string,
) (totalDeleted int, handled bool) {
	cache := storagepkg.GetGlobalHighVolumeEventCache()
	if cache == nil || !cache.IsPopulatedForProject(h.projectRoot) || !cache.HasStatus() {
		return 0, false
	}
	idsToDelete := cache.QueryOldestByKindExcludingStatus(kind, toDelete, protectStatuses)
	return h.enforceMaxCountHVWithIDs(
		ctx, secCtx, jobID, kind, idsToDelete,
		toDelete, batchSize, bulkDeleteWorkers, maxCount,
		false,
		LogEventRetentionToleranceUsingHVCacheExcludeProtectMaxCount,
		LogEventRetentionToleranceBulkDeleteMaxCountCachePathFailed,
		LogEventRetentionToleranceEnforcedMaxCountDeletedOldestCacheExcludeProtect,
	)
}

func (h *RetentionToleranceHandler) resolveKindCountForMaxCount(
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	jobID, kind string,
) (int, []string, error) {
	var count int
	var err error
	if isHighVolumeKind(kind) && h.projectRoot != emptyValue {
		if cache := storagepkg.GetGlobalHighVolumeEventCache(); cache != nil && cache.IsPopulatedForProject(h.projectRoot) {
			count = cache.CountByKind(kind)
			// Stream registry is authoritative for stream-backed kinds.
			if storagepkg.StreamStorageEnabledForKind(kind) {
				if regN := len(storagepkg.ListStreamIDsFromPersistentRegistry(h.projectRoot, kind)); regN > count {
					count = regN
				}
			}
			return count, nil, nil
		}
	}
	count, err = h.storage.Count(ctx, secCtx, storagepkg.ListFilter{Kind: kind})
	if err == nil {
		return count, nil, nil
	}
	RetentionToleranceLog(h.logger).Warn(LogEventRetentionToleranceCountFailedCASFallback).
		JobID(jobID).
		Kind(kind).
		WithError(err).
		Log()
	if fileStorage, ok := h.storage.(*storagepkg.FileObjectStorage); ok {
		if cas, casErr := fileStorage.GetContentAddressableStorage(kind); casErr == nil && cas != nil {
			if ids, listErr := cas.ListIDs(); listErr == nil {
				RetentionToleranceLog(h.logger).Info(LogEventRetentionToleranceUsingCASIndexCountFallback).
					JobID(jobID).
					Kind(kind).
					Count(len(ids)).
					Log()
				return len(ids), ids, nil
			}
		}
	}
	return count, nil, err
}

func (h *RetentionToleranceHandler) lookupCASOldestIDsForMaxCount(
	jobID, kind string,
	toDelete, batchSize, maxBatches int,
	protectStatuses []string,
) []string {
	var allIDs []string
	if fileStorage, ok := h.storage.(*storagepkg.FileObjectStorage); ok {
		if cas, casErr := fileStorage.GetContentAddressableStorage(kind); casErr == nil && cas != nil {
			if idx := cas.GetIndex(); idx != nil {
				limit := toDelete
				maxToProcess := batchSize * maxBatches
				if maxBatches != retentionToleranceUnlimitedMaxBatches && limit > maxToProcess {
					limit = maxToProcess
				} else if limit > 100000 {
					limit = 100000
				}
				if len(protectStatuses) > 0 {
					limit *= 5
				}
				allIDs = idx.OldestIDs(limit)
			}
		}
	}
	if len(allIDs) == 0 {
		RetentionToleranceLog(h.logger).Warn(LogEventRetentionToleranceCASUnavailableListFallback).
			JobID(jobID).
			Kind(kind).
			Log()
	}
	return allIDs
}

func (h *RetentionToleranceHandler) enforceMaxCountCASFastPath(
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	jobID, kind string,
	allIDs []string,
	toDelete, batchSize, bulkDeleteWorkers int,
) int {
	if kind == objects.KindAuditEvent {
		coverage, ok := loadAuditAggregationCoverage(ctx, h.storage, secCtx, nil)
		if !ok || len(coverage) == 0 {
			return 0
		}
		allIDs = coverage.filterIDs(ctx, h.storage, secCtx, allIDs)
		if len(allIDs) == 0 {
			return 0
		}
	}
	RetentionToleranceLog(h.logger).Info(LogEventRetentionToleranceFastPathCASDelete).
		JobID(jobID).
		Kind(kind).
		Int("total_ids", len(allIDs)).
		Int("to_delete", toDelete).
		Log()

	var totalDeleted int
	interrupt := concurrency.NewInterruptChecker(concurrency.DefaultInterruptCheckFrequency)
	for i := 0; i < len(allIDs) && totalDeleted < toDelete; i += batchSize {
		if err := interrupt.Check(ctx); err != nil {
			RetentionToleranceLog(h.logger).Warn(LogEventRetentionToleranceMaxCountFastPathCancelled).
				JobID(jobID).
				Kind(kind).
				Int("total_deleted", totalDeleted).
				WithError(err).
				Log()
			break
		}
		batch := allIDs[i:]
		if len(batch) > batchSize {
			batch = batch[:batchSize]
		}
		if totalDeleted+len(batch) > toDelete {
			batch = batch[:toDelete-totalDeleted]
		}
		if len(batch) == 0 {
			break
		}
		h.emitProgress(fmt.Sprintf("Enforcing max_count %s: batch %d (deleting %d objects)...", kind, (i/batchSize)+1, len(batch)))
		n, ok := h.bulkDeleteRetentionBatch(ctx, secCtx, jobID, kind, batch, false, bulkDeleteWorkers, LogEventRetentionToleranceBulkDeleteEnforceMaxCountFailed)
		if !ok {
			break
		}
		totalDeleted += n
		storagepkg.InvalidateListCacheForKind(kind)
		if n == 0 && totalDeleted == 0 {
			break
		}
	}
	return totalDeleted
}

func normalizeMaxCountBatchConfig(batchSize, maxBatches int) (int, int) {
	if batchSize <= 0 {
		batchSize = defaultRetentionToleranceBatchSize
	}
	switch {
	case maxBatches == -1:
		maxBatches = retentionToleranceUnlimitedMaxBatches
	case maxBatches <= 0:
		maxBatches = defaultRetentionToleranceMaxBatches
	}
	return batchSize, maxBatches
}

func (h *RetentionToleranceHandler) finalizeMaxCountDeletion(jobID, kind string, count, maxCount, totalDeleted int) {
	if totalDeleted <= 0 {
		return
	}
	RetentionToleranceLog(h.logger).Info(LogEventRetentionToleranceEnforcedMaxCountDeletedOldestObjects).
		JobID(jobID).
		Kind(kind).
		Deleted(totalDeleted).
		MaxCount(maxCount).
		Int("remaining_over_limit", count-totalDeleted-maxCount).
		Log()
	if isHighVolumeKind(kind) {
		if cache := storagepkg.GetGlobalHighVolumeEventCache(); cache != nil {
			cache.InvalidateForProject(h.projectRoot)
		}
	}
}

// enforceMaxCount deletes oldest objects (not in protect_statuses) when count > max_count.
// Processes in batches to avoid timeouts and memory issues when there are many objects to delete.
// If count > max_count and no deletable candidates (all in active-like status), returns ErrObjectOverfill so a human must resolve.
func (h *RetentionToleranceHandler) enforceMaxCount(
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	storageCtx pkgctx.ChainableContext,
	jobID, kind string,
	maxCount int,
	protectStatuses []string,
	batchSize, maxBatches, bulkDeleteWorkers int,
) (int, error) {
	batchSize, maxBatches = normalizeMaxCountBatchConfig(batchSize, maxBatches)
	if kind == objects.KindAuditEvent {
		coverage, ok := loadAuditAggregationCoverage(ctx, h.storage, secCtx, asStorageContext(storageCtx))
		if !ok || len(coverage) == 0 {
			return 0, nil
		}
	}
	h.emitProgress(fmt.Sprintf("Enforcing max_count for %s (max=%d)...", kind, maxCount))

	count, allIDs, err := h.resolveKindCountForMaxCount(ctx, secCtx, jobID, kind)
	if err != nil || count <= maxCount {
		logging.LogSwallowedError(err)
		return 0, nil
	}
	toDelete := count - maxCount
	if toDelete <= 0 {
		return 0, nil
	}
	RetentionToleranceLog(h.logger).Info(LogEventRetentionToleranceEnforcingMaxCountExceeds).
		JobID(jobID).
		Kind(kind).
		Count(count).
		MaxCount(maxCount).
		ToDelete(toDelete).
		BatchSize(batchSize).
		MaxBatches(maxBatches).
		Log()

	storagepkg.InvalidateListCacheForKind(kind)

	if maxBatches != retentionToleranceUnlimitedMaxBatches {
		if maxToProcess := batchSize * maxBatches; toDelete > maxToProcess {
			RetentionToleranceLog(h.logger).Info(LogEventRetentionToleranceLimitingMaxCountToBatchLimit).
				JobID(jobID).
				Kind(kind).
				ToDelete(toDelete).
				Int("max_to_process", maxToProcess).
				Log()
			toDelete = maxToProcess
		}
	}

	if isHighVolumeKind(kind) && h.projectRoot != emptyValue {
		if len(protectStatuses) == 0 {
			if td, done := h.enforceMaxCountViaHVNoProtect(ctx, secCtx, jobID, kind, toDelete, batchSize, bulkDeleteWorkers, maxCount); done {
				return td, nil
			}
		} else if td, done := h.enforceMaxCountViaHVWithProtect(ctx, secCtx, jobID, kind, toDelete, batchSize, bulkDeleteWorkers, maxCount, protectStatuses); done {
			return td, nil
		}
	}

	if len(allIDs) == 0 {
		allIDs = h.lookupCASOldestIDsForMaxCount(jobID, kind, toDelete, batchSize, maxBatches, protectStatuses)
	}

	var totalDeleted int
	if len(allIDs) > 0 && len(protectStatuses) == 0 {
		totalDeleted = h.enforceMaxCountCASFastPath(ctx, secCtx, jobID, kind, allIDs, toDelete, batchSize, bulkDeleteWorkers)
	} else {
		if len(allIDs) > 0 {
			RetentionToleranceLog(h.logger).Info(LogEventRetentionToleranceUsingBatchedListMaxCountProtect).
				JobID(jobID).
				Kind(kind).
				Int("to_delete", toDelete).
				Log()
		}
		var batchedErr error
		totalDeleted, batchedErr = h.enforceMaxCountBatchedList(ctx, secCtx, storageCtx, jobID, kind, toDelete, protectStatuses, batchSize, maxBatches, bulkDeleteWorkers, count, maxCount, allIDs)
		if batchedErr != nil {
			return 0, batchedErr
		}
	}

	h.finalizeMaxCountDeletion(jobID, kind, count, maxCount, totalDeleted)
	return totalDeleted, nil
}

func (h *RetentionToleranceHandler) logOverfillError(jobID, kind string, count, maxCount int) error {
	overfillErr := errfmt.Errorf("kind %s: %w (count=%d max_count=%d)", kind, ErrObjectOverfill, count, maxCount)
	RetentionToleranceLog(h.logger).Error(LogEventRetentionToleranceObjectOverfillProtectedStatus, overfillErr).
		JobID(jobID).
		Kind(kind).
		Int("count", count).
		Int("max_count", maxCount).
		Log()
	return overfillErr
}

func (h *RetentionToleranceHandler) enforceMaxCountBatchedListByIDs(
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	storageCtx pkgctx.ChainableContext,
	jobID, kind string,
	toDelete int,
	protectStatuses []string,
	batchSize, bulkDeleteWorkers int,
	count, maxCount int,
	allIDs []string,
) (int, error) {
	totalDeleted := 0
	interrupt := concurrency.NewInterruptChecker(concurrency.DefaultInterruptCheckFrequency)
	for i := 0; i < len(allIDs) && totalDeleted < toDelete; i += batchSize {
		if err := interrupt.Check(ctx); err != nil {
			RetentionToleranceLog(h.logger).Warn(LogEventRetentionToleranceMaxCountBatchedListCancelled).
				JobID(jobID).
				Kind(kind).
				Int("batches_processed", i/batchSize).
				Int("total_deleted", totalDeleted).
				WithError(err).
				Log()
			break
		}
		end := i + batchSize
		if end > len(allIDs) {
			end = len(allIDs)
		}
		chunkFilters := map[string]any{
			objects.FieldKeyID: map[string]any{"$in": allIDs[i:end]},
		}
		if len(protectStatuses) > 0 {
			chunkFilters[objects.FieldKeyStatus] = map[string]any{"$nin": protectStatuses}
		}
		h.emitProgress(fmt.Sprintf("Enforcing max_count %s: ID batch %d/%d (deleted: %d/%d)...", kind, (i/batchSize)+1, (len(allIDs)+batchSize-1)/batchSize, totalDeleted, toDelete))
		result, err := h.storage.List(ctx, secCtx, asStorageContext(storageCtx), storagepkg.ListFilter{
			Kind:    kind,
			Limit:   batchSize,
			Filters: chunkFilters,
		})
		if err != nil || len(result.Objects) == 0 {
			continue
		}
		objs := result.Objects
		if kind == objects.KindAuditEvent {
			coverage, ok := loadAuditAggregationCoverage(ctx, h.storage, secCtx, asStorageContext(storageCtx))
			if !ok || len(coverage) == 0 {
				return 0, nil
			}
			objs = coverage.filterObjects(objs)
			if len(objs) == 0 {
				continue
			}
		}
		batchToDelete := objects.ExtractNonEmptyObjectIDs(objs)
		if len(batchToDelete) == 0 {
			continue
		}
		if totalDeleted+len(batchToDelete) > toDelete {
			batchToDelete = batchToDelete[:toDelete-totalDeleted]
		}
		n, ok := h.bulkDeleteRetentionBatch(ctx, secCtx, jobID, kind, batchToDelete, false, bulkDeleteWorkers, LogEventRetentionToleranceBulkDeleteEnforceMaxCountBatchedListFailed)
		if !ok {
			break
		}
		totalDeleted += n
		storagepkg.InvalidateListCacheForKind(kind)
	}
	if totalDeleted == 0 && len(allIDs) > 0 && toDelete > 0 {
		if kind == objects.KindAuditEvent {
			return 0, nil
		}
		return 0, h.logOverfillError(jobID, kind, count, maxCount)
	}
	return totalDeleted, nil
}

// enforceMaxCountBatchedList uses batched List (filter status $nin protectStatuses, sort by created_at) + delete.
// Avoids per-object Read() when protect_statuses is set. Returns (deleted count, nil) or (0, ErrObjectOverfill).
func (h *RetentionToleranceHandler) enforceMaxCountBatchedList(
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	storageCtx pkgctx.ChainableContext,
	jobID, kind string,
	toDelete int,
	protectStatuses []string,
	batchSize, maxBatches, bulkDeleteWorkers int,
	count, maxCount int,
	allIDs []string,
) (int, error) {
	if len(allIDs) > 0 {
		return h.enforceMaxCountBatchedListByIDs(ctx, secCtx, storageCtx, jobID, kind, toDelete, protectStatuses, batchSize, bulkDeleteWorkers, count, maxCount, allIDs)
	}
	filters := buildStatusExclusionFilter(protectStatuses)
	totalDeleted := 0
	interrupt := concurrency.NewInterruptChecker(concurrency.DefaultInterruptCheckFrequency)

	var interruptErr error
	var listErr error
	for batch := 0; batch < maxBatches && totalDeleted < toDelete; batch++ {
		if err := interrupt.Check(ctx); err != nil {
			interruptErr = err
			RetentionToleranceLog(h.logger).Warn(LogEventRetentionToleranceMaxCountBatchedListCancelled).
				JobID(jobID).
				Kind(kind).
				Int("batches_processed", batch).
				Int("total_deleted", totalDeleted).
				WithError(err).
				Log()
			break
		}
		batchLimit := batchSize
		if remaining := toDelete - totalDeleted; remaining < batchLimit {
			batchLimit = remaining
		}
		if maxBatches == retentionToleranceUnlimitedMaxBatches {
			h.emitProgress(fmt.Sprintf("Enforcing max_count %s: batch %d (unlimited cap) (deleted: %d/%d)...", kind, batch+1, totalDeleted, toDelete))
		} else {
			h.emitProgress(fmt.Sprintf("Enforcing max_count %s: batch %d/%d (deleted: %d/%d)...", kind, batch+1, maxBatches, totalDeleted, toDelete))
		}
		result, err := h.storage.List(ctx, secCtx, asStorageContext(storageCtx), storagepkg.ListFilter{
			Kind:    kind,
			Limit:   batchLimit,
			Filters: filters,
		})
		if err != nil || len(result.Objects) == 0 {
			listErr = err
			break
		}
		objs := result.Objects
		if kind == objects.KindAuditEvent {
			coverage, ok := loadAuditAggregationCoverage(ctx, h.storage, secCtx, asStorageContext(storageCtx))
			if !ok || len(coverage) == 0 {
				return 0, nil
			}
			objs = coverage.filterObjects(objs)
			if len(objs) == 0 {
				break
			}
		}
		ids := objects.ExtractNonEmptyObjectIDs(objs)
		if len(ids) == 0 {
			if totalDeleted == 0 {
				return 0, h.logOverfillError(jobID, kind, count, maxCount)
			}
			break
		}
		n, ok := h.bulkDeleteRetentionBatch(ctx, secCtx, jobID, kind, ids, false, bulkDeleteWorkers, LogEventRetentionToleranceBulkDeleteEnforceMaxCountBatchedListFailed)
		if !ok {
			break
		}
		totalDeleted += n
		storagepkg.InvalidateListCacheForKind(kind)
		if h.projectRoot != emptyValue {
			if queue := caspkg.GetListingIndexWriteQueueForProjectRoot(h.projectRoot); queue != nil {
				logging.LogSwallowedError(queue.FlushKind(kind, 5*time.Second))
			}
		}
		if n < len(ids) {
			break
		}
	}
	logging.LogSwallowedError(interruptErr)
	logging.LogSwallowedError(listErr)
	return totalDeleted, nil
}
