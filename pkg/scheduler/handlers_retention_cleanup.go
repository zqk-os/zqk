package scheduler

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	caspkg "github.com/zqk-os/zqk/pkg/storage/cas"

	"github.com/zqk-os/zqk/pkg/concurrency"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	storagepkg "github.com/zqk-os/zqk/pkg/storage"
)

func resolveRetentionStorageContext(storageCtx pkgctx.ChainableContext) *pkgctx.StorageContext {
	if sc, ok := storageCtx.(*pkgctx.StorageContext); ok {
		return sc
	}
	return nil
}

// cleanupOldObjects lists objects of kind with created_at < cutoff and status not in protect_statuses, then deletes in batches.
// Strategy does not remove objects in active-like status.
func (h *RetentionToleranceHandler) cleanupOldObjects(
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	storageCtx pkgctx.ChainableContext,
	jobID, kind string,
	cutoff time.Time,
	protectStatuses []string,
	batchSize, maxBatches, bulkDeleteWorkers int,
) int {
	batchSize, maxBatches = normalizeRetentionBatchLimits(batchSize, maxBatches)

	cutoffStr := cutoff.Format(time.RFC3339)
	// Fast path: high volume cache avoids full List() and Stream Registry parsing overheads.
	if deleted, handled := h.cleanupOldObjectsFastPath(ctx, secCtx, jobID, kind, cutoff, protectStatuses, batchSize, maxBatches, bulkDeleteWorkers); handled {
		return deleted
	}

	return h.cleanupOldObjectsSlowPath(ctx, secCtx, storageCtx, jobID, kind, protectStatuses, batchSize, maxBatches, bulkDeleteWorkers, cutoffStr)
}

func (h *RetentionToleranceHandler) cleanupOldObjectsFastPath(
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	jobID, kind string,
	cutoff time.Time,
	protectStatuses []string,
	batchSize, maxBatches, bulkDeleteWorkers int,
) (int, bool) {
	if !storagepkg.IsHighVolumeKindForCache(kind) {
		return 0, false
	}
	cache := storagepkg.GetGlobalHighVolumeEventCache()
	if cache == nil || !cache.IsPopulatedForProject(h.projectRoot) {
		return 0, false
	}

	toDelete := batchSize * maxBatches
	if maxBatches == retentionToleranceUnlimitedMaxBatches {
		toDelete = cache.CountByKind(kind)
	}

	// If we have protect statuses, request more IDs from the cache so we still have enough after filtering
	queryCount := toDelete
	if len(protectStatuses) > 0 {
		queryCount = toDelete * 5
		if queryCount > cache.CountByKind(kind) {
			queryCount = cache.CountByKind(kind)
		}
	}

	idsToDelete := cache.QueryOlderThan(cutoff, queryCount)
	if len(idsToDelete) == 0 {
		// If cache is populated but QueryOlderThan returned 0 items, DO NOT fall back.
		return 0, true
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

	if len(protectStatuses) > 0 {
		idsToDelete = h.filterProtectedRetentionIDs(ctx, secCtx, idsToDelete, protectStatuses, toDelete)
	}
	if len(idsToDelete) == 0 {
		// If the cache was populated but yielded 0 items to delete (either because none were older than cutoff,
		// or all were protected statuses), DO NOT fall back to the slow path. For high volume stream kinds,
		// the slow path will OOM. We trust the cache.
		return 0, true
	}

	RetentionToleranceLog(h.logger).Info(LogEventRetentionToleranceCleanedUpByTolerance).
		JobID(jobID).
		Kind(kind).
		CandidateCount(len(idsToDelete)).
		Log()

	totalDeleted := h.deleteFastPathBatches(ctx, secCtx, kind, idsToDelete, batchSize, bulkDeleteWorkers)
	if totalDeleted > 0 {
		cache.InvalidateForProject(h.projectRoot)
	}
	return totalDeleted, true
}

func (h *RetentionToleranceHandler) filterProtectedRetentionIDs(
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	idsToDelete, protectStatuses []string,
	limit int,
) []string {
	var filteredIDs []string
	for _, id := range idsToDelete {
		obj, err := h.storage.Read(ctx, secCtx, id)
		if err == nil {
			status := objects.GetString(obj, objects.FieldKeyStatus)
			if !retentionStatusProtected(status, protectStatuses) {
				filteredIDs = append(filteredIDs, id)
				if len(filteredIDs) >= limit {
					break
				}
			}
		} else if errors.Is(err, storagepkg.ErrObjectNotFound) || strings.Contains(err.Error(), "not found") {
			// If it's not found, it's already deleted or phantom, so we can "delete" it to clear it
			filteredIDs = append(filteredIDs, id)
			if len(filteredIDs) >= limit {
				break
			}
		}
	}
	return filteredIDs
}

func retentionStatusProtected(status string, protectStatuses []string) bool {
	for _, p := range protectStatuses {
		if status == p {
			return true
		}
	}
	return false
}

func (h *RetentionToleranceHandler) deleteFastPathBatches(
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	kind string,
	idsToDelete []string,
	batchSize, bulkDeleteWorkers int,
) int {
	var totalDeleted int
	interrupt := concurrency.NewInterruptChecker(concurrency.DefaultInterruptCheckFrequency)
	for i := 0; i < len(idsToDelete) && totalDeleted < len(idsToDelete); i += batchSize {
		if err := interrupt.Check(ctx); err != nil {
			break
		}
		end := i + batchSize
		if end > len(idsToDelete) {
			end = len(idsToDelete)
		}
		batch := idsToDelete[i:end]

		h.emitProgress(fmt.Sprintf("Cleanup (fast-path) %s: batch %d/%d...", kind, (i/batchSize)+1, (len(idsToDelete)+batchSize-1)/batchSize))
		// CRITICAL: force=true bypasses f.Get(), which completely bypasses loadStreamRegistrySnapshot() memory OOMs!
		n, delErr := h.bulkDeleteRetentionIDs(ctx, secCtx, batch, true, bulkDeleteWorkers)
		if delErr == nil {
			totalDeleted += n
		}
		storagepkg.InvalidateListCacheForKind(kind)
	}
	return totalDeleted
}

func (h *RetentionToleranceHandler) bulkDeleteRetentionIDs(
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	ids []string,
	force bool,
	bulkDeleteWorkers int,
) (int, error) {
	if fileStorage, ok := h.storage.(*storagepkg.FileObjectStorage); ok {
		optRes, delErr := fileStorage.BulkDeleteOptimized(ctx, secCtx, ids, force, bulkDeleteWorkers)
		if delErr != nil {
			return 0, delErr
		}
		return optRes.SuccessCount, nil
	}
	bulkRes, delErr := h.storage.BulkDelete(ctx, secCtx, ids, force)
	if delErr != nil {
		return 0, delErr
	}
	return bulkRes.SuccessCount, nil
}

func (h *RetentionToleranceHandler) collectCASOldestRetentionIDs(kind string, batchSize, maxBatches int) []string {
	fileStorage, ok := h.storage.(*storagepkg.FileObjectStorage)
	if !ok {
		return nil
	}
	cas, casErr := fileStorage.GetContentAddressableStorage(kind)
	if casErr != nil || cas == nil {
		return nil
	}
	idx := cas.GetIndex()
	if idx == nil {
		return nil
	}
	limit := batchSize * maxBatches
	if maxBatches == retentionToleranceUnlimitedMaxBatches {
		limit = 100000
	} else {
		limit *= 2
	}
	return idx.OldestIDs(limit)
}

func (h *RetentionToleranceHandler) invalidateHighVolumeCacheIfNeeded(kind string, totalDeleted int) {
	if totalDeleted > 0 && isHighVolumeKind(kind) {
		if cache := storagepkg.GetGlobalHighVolumeEventCache(); cache != nil {
			cache.InvalidateForProject(h.projectRoot)
		}
	}
}

func (h *RetentionToleranceHandler) cleanupOldObjectsSlowPath(
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	storageCtx pkgctx.ChainableContext,
	jobID, kind string,
	protectStatuses []string,
	batchSize, maxBatches, bulkDeleteWorkers int,
	cutoffStr string,
) int {
	if kind == objects.KindAuditEvent {
		coverage, ok := loadAuditAggregationCoverage(ctx, h.storage, secCtx, resolveRetentionStorageContext(storageCtx))
		if !ok || len(coverage) == 0 {
			return 0
		}
	}
	if !storagepkg.StreamStorageEnabledForKind(kind) {
		if allIDs := h.collectCASOldestRetentionIDs(kind, batchSize, maxBatches); len(allIDs) > 0 {
			totalDeleted := h.cleanupOldObjectsByIDChunks(ctx, secCtx, storageCtx, jobID, kind, protectStatuses, batchSize, maxBatches, bulkDeleteWorkers, cutoffStr, allIDs)
			h.invalidateHighVolumeCacheIfNeeded(kind, totalDeleted)
			return totalDeleted
		}
	}

	filters := buildStatusExclusionFilter(protectStatuses)
	filters[objects.FieldKeyCreatedAt] = map[string]any{"$lt": cutoffStr}
	totalDeleted := h.cleanupOldObjectsByFilterScan(ctx, secCtx, storageCtx, jobID, kind, filters, batchSize, maxBatches, bulkDeleteWorkers)
	h.invalidateHighVolumeCacheIfNeeded(kind, totalDeleted)
	return totalDeleted
}

func (h *RetentionToleranceHandler) listAndDeleteRetentionBatch(
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	storageCtx pkgctx.ChainableContext,
	jobID, kind string,
	filters map[string]any,
	batchSize, bulkDeleteWorkers int,
) (deleted int, matched int, ok bool) {
	result, err := h.storage.List(ctx, secCtx, resolveRetentionStorageContext(storageCtx), storagepkg.ListFilter{
		Kind:    kind,
		Filters: filters,
		Limit:   batchSize,
	})
	if err != nil || len(result.Objects) == 0 {
		return 0, 0, true
	}
	objs := result.Objects
	if kind == objects.KindAuditEvent {
		coverage, ok := loadAuditAggregationCoverage(ctx, h.storage, secCtx, resolveRetentionStorageContext(storageCtx))
		if !ok || len(coverage) == 0 {
			return 0, 0, true
		}
		objs = coverage.filterObjects(objs)
		if len(objs) == 0 {
			return 0, 0, true
		}
	}
	ids := objects.ExtractNonEmptyObjectIDs(objs)
	if len(ids) == 0 {
		return 0, 0, true
	}
	n, delErr := h.bulkDeleteRetentionIDs(ctx, secCtx, ids, false, bulkDeleteWorkers)
	if delErr != nil {
		RetentionToleranceLog(h.logger).Warn(LogEventRetentionToleranceBulkDeleteCleanupByAgeFailed).
			WithFields(append(jobLogFieldsByIDAndErr(jobID, delErr), logging.String("kind", kind))...).
			Log()
		return 0, len(ids), false
	}
	storagepkg.InvalidateListCacheForKind(kind)
	return n, len(ids), true
}

func (h *RetentionToleranceHandler) cleanupOldObjectsByIDChunks(
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	storageCtx pkgctx.ChainableContext,
	jobID, kind string,
	protectStatuses []string,
	batchSize, maxBatches, bulkDeleteWorkers int,
	cutoffStr string,
	allIDs []string,
) int {
	interrupt := concurrency.NewInterruptChecker(concurrency.DefaultInterruptCheckFrequency)
	totalDeleted := 0
	for i := 0; i < len(allIDs); i += batchSize {
		if err := interrupt.Check(ctx); err != nil {
			break
		}
		if maxBatches != retentionToleranceUnlimitedMaxBatches && (i/batchSize) >= maxBatches {
			break
		}

		end := i + batchSize
		if end > len(allIDs) {
			end = len(allIDs)
		}
		chunk := allIDs[i:end]

		h.emitProgress(fmt.Sprintf("Cleanup %s: batch %d/%d (using ID pagination)...", kind, (i/batchSize)+1, (len(allIDs)+batchSize-1)/batchSize))

		chunkFilters := map[string]any{
			objects.FieldKeyID:        map[string]any{"$in": chunk},
			objects.FieldKeyCreatedAt: map[string]any{"$lt": cutoffStr},
		}
		if len(protectStatuses) > 0 {
			chunkFilters[objects.FieldKeyStatus] = map[string]any{"$nin": protectStatuses}
		}

		n, _, ok := h.listAndDeleteRetentionBatch(ctx, secCtx, storageCtx, jobID, kind, chunkFilters, batchSize, bulkDeleteWorkers)
		if !ok {
			break
		}
		totalDeleted += n
	}
	return totalDeleted
}

func (h *RetentionToleranceHandler) cleanupOldObjectsByFilterScan(
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	storageCtx pkgctx.ChainableContext,
	jobID, kind string,
	filters map[string]any,
	batchSize, maxBatches, bulkDeleteWorkers int,
) int {
	var totalDeleted int
	interrupt := concurrency.NewInterruptChecker(concurrency.DefaultInterruptCheckFrequency)
	for batch := 0; batch < maxBatches; batch++ {
		if err := interrupt.Check(ctx); err != nil {
			break
		}
		if maxBatches == retentionToleranceUnlimitedMaxBatches {
			h.emitProgress(fmt.Sprintf("Cleanup %s: batch %d (unlimited cap)...", kind, batch+1))
		} else {
			h.emitProgress(fmt.Sprintf("Cleanup %s: batch %d/%d...", kind, batch+1, maxBatches))
		}
		n, matched, ok := h.listAndDeleteRetentionBatch(ctx, secCtx, storageCtx, jobID, kind, filters, batchSize, bulkDeleteWorkers)
		if !ok || matched == 0 {
			break
		}
		totalDeleted += n

		if h.projectRoot != emptyValue {
			if queue := caspkg.GetListingIndexWriteQueueForProjectRoot(h.projectRoot); queue != nil {
				logging.LogSwallowedError(queue.FlushKind(kind, 5*time.Second))
			}
		}
		if n < matched {
			break
		}
	}
	return totalDeleted
}
