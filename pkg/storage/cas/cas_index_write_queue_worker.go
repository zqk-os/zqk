package cas

import (
	"context"
	"fmt"
	"maps"
	"time"

	"github.com/zqk-os/zqk/pkg/concurrency"
	file_pkg "github.com/zqk-os/zqk/pkg/storage/file"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/storage/filecas"
)

// wakeWorkerIfNeeded starts the worker if it's not already running and the queue has not shut down.
// Synchronizes with Shutdown() via sendMu so wg.Add(1) always happens-before wg.Wait().
func (iq *indexQueue) wakeWorkerIfNeeded() {
	iq.sendMu.RLock()
	defer iq.sendMu.RUnlock()
	if iq.isClosedOrClosing() {
		return
	}
	iq.wakeWorkerLocked()
}

// wakeWorkerLocked starts the worker if it's not already running.
// Caller must hold iq.sendMu.RLock() and have verified !iq.isClosedOrClosing().
func (iq *indexQueue) wakeWorkerLocked() {
	// Try to set workerRunning from 0 to 1 (atomic compare-and-swap)
	if iq.workerRunning.CompareAndSwap(0, 1) {
		// Successfully acquired lock - start worker
		wgID := fmt.Sprintf("%s_worker", iq.queueID)
		wg := iq.wgManager.CreateGroupForGoroutine(wgID, ConstStreamCasIndexWriteQueueWorker)
		goroutinelabels.NewGoroutine(ConstStreamCasIndexWriteQueueWorker, fmt.Sprintf(ConstStreamProcessingCasIndexWriteQueueForStr, iq.kind)).
			WithWaitGroup(wg).
			StartSimple(iq.startWorker)
	}
	// If worker is already running, do nothing (worker will process the new item)
}

// startWorker starts the background worker that processes index updates in batches
// Implements on-demand pattern: processes batches until idle timeout, then shuts down
// This ensures all updates are serialized and prevents race conditions
// Batches are processed when either:
//   - Batch size reaches casIndexBatchSize (100 requests)
//   - casIndexBatchTimeout (200ms) elapses
func (iq *indexQueue) startWorker() {
	defer func() {
		iq.workerRunning.Store(0)
		// Restart only when the channel is still open and the queue context is live.
		if len(iq.queue) > 0 && !iq.isClosedOrClosing() && (iq.ctx == nil || iq.ctx.Err() == nil) {
			iq.wakeWorkerIfNeeded()
		}
	}()

	iq.emitWorkerLifecycle("start")

	batch := make([]*indexUpdateRequest, 0, iq.batchSize)
	batchTicker := time.NewTicker(iq.timeout)
	defer batchTicker.Stop()

	idleTicker := time.NewTicker(casIndexIdleTimeout)
	defer idleTicker.Stop()

	const bulkIndexFlushGrace = 500 * time.Millisecond
	lastWorkTime := time.Now()
	for {
		select {
		case <-iq.ctx.Done():
			batch = iq.drainRemainingRequests(batch)
			iq.flushShutdownBatch(batch)
			return
		case req, ok := <-iq.queue:
			if !ok {
				iq.flushShutdownBatch(batch)
				return
			}
			lastWorkTime = time.Now()
			idleTicker.Stop()
			idleTicker.Reset(casIndexIdleTimeout)
			batch = iq.appendAndMaybeFlushBatch(batch, req, batchTicker)
		case <-iq.flushReqCh:
			if iq.ctx.Err() != nil {
				continue
			}
			batch = iq.drainRemainingRequests(batch)
			if len(batch) > 0 {
				lastWorkTime = time.Now()
				batch = iq.flushBatchAndReset(batch)
			}
		case <-batchTicker.C:
			if iq.ctx.Err() != nil {
				continue
			}
			if len(batch) > 0 {
				// During ref-counted bulk seeding/restore, coalesce partial batches until
				// batchSize, explicit FlushKindContext (flushReqCh), or bulkIndexFlushGrace.
				if filecas.GetSkipIndexUpdateWait() && len(batch) < iq.batchSize && time.Since(lastWorkTime) < bulkIndexFlushGrace {
					continue
				}
				lastWorkTime = time.Now()
				batch = iq.flushBatchAndReset(batch)
			}
		case <-idleTicker.C:
			if iq.ctx.Err() != nil {
				continue
			}
			if iq.handleIdleTicker(len(batch), &lastWorkTime, idleTicker) {
				iq.emitWorkerLifecycle("shutdown")
				return
			}
		}
	}
}

func (iq *indexQueue) emitWorkerLifecycle(status string) {
	eventFmt := ConstStreamEmittingWorkerShutdownEventForStr
	if status == "start" {
		eventFmt = ConstStreamEmittingWorkerStartEventForStr
	}
	iq.dispatchBatchEvent(
		ConstStreamCasIndexWorkerLifecycle,
		fmt.Sprintf(eventFmt, iq.kind),
		0,
		0,
		status,
		nil,
	)
}

func (iq *indexQueue) drainRemainingRequests(batch []*indexUpdateRequest) []*indexUpdateRequest {
	for {
		select {
		case req, ok := <-iq.queue:
			if !ok {
				return batch
			}
			batch = append(batch, req)
		default:
			return batch
		}
	}
}

func (iq *indexQueue) flushShutdownBatch(batch []*indexUpdateRequest) {
	if len(batch) > 0 {
		err := iq.processBatch(batch)
		if err != nil {
			logging.FluentEvent(logging.NewEventLogger(pkgctx.NewSystemContext())).Error(fmt.Sprintf(ConstStreamFailedToProcessFinalBatchForStrDuringShutdownValN, iq.kind, err), nil).Log()
		}
		for _, req := range batch {
			signalIndexUpdateCompletion(req, err)
		}
		iq.pendingItems.Add(int64(-len(batch)))
	}
	iq.emitWorkerLifecycle("shutdown")
}

func (iq *indexQueue) appendAndMaybeFlushBatch(
	batch []*indexUpdateRequest,
	req *indexUpdateRequest,
	batchTicker *time.Ticker,
) []*indexUpdateRequest {
	batch = append(batch, req)
	if len(batch) < iq.batchSize {
		return batch
	}
	batch = iq.flushBatchAndReset(batch)
	batchTicker.Stop()
	batchTicker.Reset(iq.timeout)
	return batch
}

func (iq *indexQueue) flushBatchAndReset(batch []*indexUpdateRequest) []*indexUpdateRequest {
	err := iq.processBatch(batch)
	for _, req := range batch {
		signalIndexUpdateCompletion(req, err)
	}
	iq.pendingItems.Add(int64(-len(batch)))
	return batch[:0]
}

func (iq *indexQueue) handleIdleTicker(batchLen int, lastWorkTime *time.Time, idleTicker *time.Ticker) bool {
	if len(iq.queue) == 0 && batchLen == 0 {
		idleDuration := time.Since(*lastWorkTime)
		if idleDuration >= casIndexIdleTimeout {
			return true
		}
		idleTicker.Stop()
		idleTicker.Reset(casIndexIdleTimeout - idleDuration)
		return false
	}
	*lastWorkTime = time.Now()
	idleTicker.Stop()
	idleTicker.Reset(casIndexIdleTimeout)
	return false
}

// processBatch processes a batch of index updates
// Reloads index once, applies all updates, saves once
// This is much more efficient than reloading/saving for each update
// Thread-safe (called from single worker goroutine, CAS has its own locks)
//
// TRACK: split the existing transactional batch path after ghost-write convergence.
func (iq *indexQueue) processBatch(batch []*indexUpdateRequest) error {
	if len(batch) == 0 {
		return nil
	}

	iq.workerProcessing.Store(1)
	defer iq.workerProcessing.Store(0)

	startTime := time.Now()
	batchSize := len(batch)

	iq.dispatchBatchEvent(
		ConstStreamListingIndexBatchEvent,
		fmt.Sprintf(ConstStreamEmittingBatchStartEventForStrSizeInt, iq.kind, batchSize),
		batchSize,
		0,
		"start",
		nil,
	)

	metrics := GetObjectStorageMetrics()
	metrics.BatchesProcessed.Add(1)
	metrics.TotalUpdatesBatched.Add(int64(batchSize))
	iq.processedTotal.Add(int64(batchSize))

	cas := iq.snapshotCAS()
	if cas == nil || cas.GetIndex() == nil {
		err := fmt.Errorf("cas instance or index is nil for kind %s", iq.kind)
		iq.dispatchBatchEvent(
			ConstStreamListingIndexBatchEvent,
			fmt.Sprintf(ConstStreamEmittingBatchStrEventForStrSizeInt, "error", iq.kind, batchSize),
			batchSize,
			time.Since(startTime),
			"error",
			err,
		)
		return err
	}

	mappingsCopy, bucketKeysCopy, createdAtsCopy := iq.mergeBatchInMemory(cas, batch, metrics)
	mappingsCopy, bucketKeysCopy, createdAtsCopy = iq.validateBatchMappings(cas, batch, mappingsCopy, bucketKeysCopy, createdAtsCopy, metrics)

	lockHandle, lockErr := iq.acquireIndexFileLock(cas.GetIndex().FilePath, metrics)
	if lockErr != nil {
		return lockErr
	}
	defer func() {
		if err := lockHandle.Release(); err != nil {
			logging.FluentEvent(logging.NewEventLogger(pkgctx.NewSystemContext())).Error(fmt.Sprintf(ConstStreamFailedToReleaseCasIndexLockForStrValN, iq.kind, err), nil).Log()
		}
	}()

	var reloaded bool
	mappingsCopy, bucketKeysCopy, createdAtsCopy, reloaded = iq.mergeDiskIndexUnderLock(cas, batch, mappingsCopy, bucketKeysCopy, createdAtsCopy)

	saveStart := time.Now()
	err := cas.GetIndex().SaveMappingsLocked(mappingsCopy, bucketKeysCopy, createdAtsCopy)
	duration := time.Since(startTime)
	saveDuration := time.Since(saveStart)

	if err == nil {
		reconcilePendingVisibilityAfterDurableSave(cas.GetIndex().FilePath, batch, mappingsCopy)
	}

	recordBatchSaveMetrics(metrics, err, duration, saveDuration, reloaded)

	status := "complete"
	if err != nil {
		status = "error"
	}
	iq.dispatchBatchEvent(
		ConstStreamListingIndexBatchEvent,
		fmt.Sprintf(ConstStreamEmittingBatchStrEventForStrSizeInt, status, iq.kind, batchSize),
		batchSize,
		duration,
		status,
		err,
	)

	return err
}

func (iq *indexQueue) snapshotCAS() CASIndexTarget {
	var cas CASIndexTarget
	if err := concurrency.RunInRLock(&iq.mu, func() error {
		cas = iq.cas
		return nil
	}); err != nil {
		logging.FluentEvent(logging.NewEventLogger(pkgctx.NewSystemContext())).Error(fmt.Sprintf(ConstStreamFailedToSnapshotCasPointerValN, err), nil).Log()
	}
	return normalizeCASIndexTarget(cas)
}

func (iq *indexQueue) mergeBatchInMemory(
	cas CASIndexTarget,
	batch []*indexUpdateRequest,
	metrics *CASMetrics,
) (mappingsCopy, bucketKeysCopy, createdAtsCopy map[string]string) {
	idx := cas.GetIndex()
	if err := concurrency.RunInLock(&idx.Mu, func() error {
		preservedMappings := make(map[string]string, len(idx.Mappings))
		if idx.Mappings != nil {
			maps.Copy(preservedMappings, idx.Mappings)
		}
		var preservedBucketKeys map[string]string
		if len(idx.BucketKeys) > 0 {
			preservedBucketKeys = make(map[string]string, len(idx.BucketKeys))
			maps.Copy(preservedBucketKeys, idx.BucketKeys)
		}

		idx.Mappings = preservedMappings
		idx.BucketKeys = preservedBucketKeys
		if idx.CreatedAt != nil {
			createdAtPreserved := make(map[string]string, len(idx.CreatedAt))
			maps.Copy(createdAtPreserved, idx.CreatedAt)
			idx.CreatedAt = createdAtPreserved
		}

		adds := applyBatchMutationsToIndex(idx, batch)
		metrics.IndexEntriesAdded.Add(adds)

		mappingsCopy = make(map[string]string, len(idx.Mappings))
		maps.Copy(mappingsCopy, idx.Mappings)
		if len(idx.BucketKeys) > 0 {
			bucketKeysCopy = make(map[string]string, len(idx.BucketKeys))
			maps.Copy(bucketKeysCopy, idx.BucketKeys)
		}
		if len(idx.CreatedAt) > 0 {
			createdAtsCopy = make(map[string]string, len(idx.CreatedAt))
			maps.Copy(createdAtsCopy, idx.CreatedAt)
		}
		return nil
	}); err != nil {
		logging.FluentEvent(logging.NewEventLogger(pkgctx.NewSystemContext())).Error(fmt.Sprintf(ConstStreamFailedToMergeBatchIntoInMemoryIndexValN, err), nil).Log()
	}
	return mappingsCopy, bucketKeysCopy, createdAtsCopy
}

func applyBatchMutationsToIndex(idx *filecas.IDIndex, batch []*indexUpdateRequest) int64 {
	var adds int64
	for _, req := range batch {
		if !req.remove {
			idx.Mappings[req.objectID] = req.hash
			adds++
			if req.bucketKey != emptyValue {
				if idx.BucketKeys == nil {
					idx.BucketKeys = make(map[string]string)
				}
				idx.BucketKeys[req.objectID] = req.bucketKey
			}
			if req.createdAt != emptyValue {
				if idx.CreatedAt == nil {
					idx.CreatedAt = make(map[string]string)
				}
				idx.CreatedAt[req.objectID] = req.createdAt
			}
			continue
		}
		delete(idx.Mappings, req.objectID)
		if idx.BucketKeys != nil {
			delete(idx.BucketKeys, req.objectID)
		}
		if idx.CreatedAt != nil {
			delete(idx.CreatedAt, req.objectID)
		}
	}
	return adds
}

func (iq *indexQueue) validateBatchMappings(
	cas CASIndexTarget,
	batch []*indexUpdateRequest,
	mappingsCopy, bucketKeysCopy, createdAtsCopy map[string]string,
	metrics *CASMetrics,
) (map[string]string, map[string]string, map[string]string) {
	validationStart := time.Now()
	strategy := GlobalValidationRegistry.GetStrategy(iq.kind)
	mappingsCopy, bucketKeysCopy, staleCount := strategy.ValidateMappings(cas.GetKindDir(), mappingsCopy, bucketKeysCopy)

	// In-flight batch adds are authoritative: async cache lag must not omit them from the
	// process view before cross-process merge (re-apply after reload is a second belt).
	for _, req := range batch {
		if req == nil || req.remove {
			continue
		}
		if req.objectID != emptyValue && req.hash != emptyValue {
			if mappingsCopy == nil {
				mappingsCopy = make(map[string]string)
			}
			mappingsCopy[req.objectID] = req.hash
			if req.bucketKey != emptyValue {
				if bucketKeysCopy == nil {
					bucketKeysCopy = make(map[string]string)
				}
				bucketKeysCopy[req.objectID] = req.bucketKey
			}
		}
	}
	if createdAtsCopy != nil && len(mappingsCopy) < len(createdAtsCopy) {
		filtered := make(map[string]string, len(mappingsCopy))
		for id := range mappingsCopy {
			if t, ok := createdAtsCopy[id]; ok {
				filtered[id] = t
			}
		}
		createdAtsCopy = filtered
	}
	validationDuration := time.Since(validationStart)

	metrics.StaleValidationTimeNs.Add(int64(validationDuration))
	if staleCount > 0 {
		metrics.StaleEntriesRemoved.Add(int64(staleCount))
	}
	kindMetrics := GlobalGetValidationMetrics(iq.kind)
	kindMetrics.RecordValidation(int64(validationDuration), len(mappingsCopy)+staleCount, staleCount)

	return mappingsCopy, bucketKeysCopy, createdAtsCopy
}

func (iq *indexQueue) acquireIndexFileLock(indexFilePath string, metrics *CASMetrics) (file_pkg.LockHandle, error) {
	lockStart := time.Now()
	lockPath := indexFilePath + ".lock"
	lockStrategy := file_pkg.NewAutoCleanupStrategy()
	lockHandle, lockErr := lockStrategy.AcquireLock(lockPath, 30*time.Second)
	if lockErr != nil {
		metrics.RecordIndexFileLock(false, time.Since(lockStart))
		return nil, errfmt.Newf(ConstStreamFailedToAcquireCasIndexLockForSave).Wrap(lockErr)
	}
	metrics.RecordIndexFileLock(true, time.Since(lockStart))
	return lockHandle, nil
}

func (iq *indexQueue) mergeDiskIndexUnderLock(
	cas CASIndexTarget,
	batch []*indexUpdateRequest,
	mappingsCopy, bucketKeysCopy, createdAtsCopy map[string]string,
) (map[string]string, map[string]string, map[string]string, bool) {
	reloaded := false
	idx := cas.GetIndex()
	if err := concurrency.RunInLock(&idx.Mu, func() error {
		processMaps := mappingsCopy
		processBuckets := bucketKeysCopy
		processCreated := createdAtsCopy
		if loadErr := idx.LoadLocked(); loadErr != nil {
			logging.LogSwallowedError(loadErr)
			return nil
		}
		reloaded = true
		mergedMaps := filecas.MergeCASIndexMaps(cas.GetKindDir(), idx.Mappings, processMaps)
		applyBatchOverlayToMapping(mergedMaps, batch, func(req *indexUpdateRequest) (string, bool) {
			if req.objectID != emptyValue && req.hash != emptyValue {
				return req.hash, true
			}
			return "", false
		})

		mergedBuckets := mergeAuxiliaryMapWithBatch(idx.BucketKeys, processBuckets, batch, func(req *indexUpdateRequest) (string, bool) {
			return req.bucketKey, req.bucketKey != emptyValue
		})
		mergedCreated := mergeAuxiliaryMapWithBatch(idx.CreatedAt, processCreated, batch, func(req *indexUpdateRequest) (string, bool) {
			return req.createdAt, req.createdAt != emptyValue
		})

		mappingsCopy = cloneOptionalMap(mergedMaps, mappingsCopy)
		bucketKeysCopy = cloneOptionalMap(mergedBuckets, bucketKeysCopy)
		createdAtsCopy = cloneOptionalMap(mergedCreated, createdAtsCopy)
		idx.Mappings = mergedMaps
		idx.BucketKeys = mergedBuckets
		idx.CreatedAt = mergedCreated
		return nil
	}); err != nil {
		logging.FluentEvent(logging.NewEventLogger(pkgctx.NewSystemContext())).Error(fmt.Sprintf(ConstStreamFailedToMergeBatchIntoInMemoryIndexValN, err), nil).Log()
	}
	return mappingsCopy, bucketKeysCopy, createdAtsCopy, reloaded
}

func applyBatchOverlayToMapping(
	target map[string]string,
	batch []*indexUpdateRequest,
	extract func(req *indexUpdateRequest) (string, bool),
) {
	for _, req := range batch {
		if req == nil {
			continue
		}
		if req.remove {
			delete(target, req.objectID)
			continue
		}
		if val, ok := extract(req); ok {
			target[req.objectID] = val
		}
	}
}

func mergeAuxiliaryMapWithBatch(
	diskMap, processMap map[string]string,
	batch []*indexUpdateRequest,
	extract func(req *indexUpdateRequest) (string, bool),
) map[string]string {
	if len(diskMap) == 0 && len(processMap) == 0 {
		return nil
	}
	merged := make(map[string]string)
	if diskMap != nil {
		maps.Copy(merged, diskMap)
	}
	for id, v := range processMap {
		merged[id] = v
	}
	applyBatchOverlayToMapping(merged, batch, extract)
	return merged
}

func cloneOptionalMap(src, fallback map[string]string) map[string]string {
	if src == nil {
		return fallback
	}
	out := make(map[string]string, len(src))
	maps.Copy(out, src)
	return out
}

func reconcilePendingVisibilityAfterDurableSave(
	indexFilePath string,
	batch []*indexUpdateRequest,
	mappingsCopy map[string]string,
) {
	var removeIDs []string
	confirmed := make(map[string]string, len(batch))
	for _, req := range batch {
		if req == nil {
			continue
		}
		if req.remove {
			removeIDs = append(removeIDs, req.objectID)
			continue
		}
		if mappingsCopy != nil && mappingsCopy[req.objectID] == req.hash {
			confirmed[req.objectID] = req.hash
		}
	}
	if len(removeIDs) > 0 {
		if pendingCache := GetCASPendingVisibilityCache(ProjectRootFromCASIndexPath(indexFilePath)); pendingCache != nil {
			if evictErr := pendingCache.EvictPendingBatch(removeIDs); evictErr != nil {
				logging.LogSwallowedError(evictErr)
			}
		}
	}
	if len(confirmed) > 0 {
		ConfirmPendingBatchAfterDurableMapping(indexFilePath, confirmed)
	}
}

func recordBatchSaveMetrics(metrics *CASMetrics, err error, duration, saveDuration time.Duration, reloaded bool) {
	batchDurationNs := int64(duration)
	if err != nil {
		metrics.BatchProcessingFailures.Add(1)
		metrics.IndexFailures.Add(1)
	} else {
		metrics.IndexSaves.Add(1)
		saveDurationNs := int64(saveDuration)
		metrics.TotalIndexTime.Add(saveDurationNs)
		metrics.TotalBatchProcessingTime.Add(batchDurationNs)
		updateAtomicMax(&metrics.MaxIndexTime, saveDurationNs)
		updateAtomicMax(&metrics.MaxBatchProcessingTime, batchDurationNs)

		batches := metrics.BatchesProcessed.Load()
		if batches > 0 {
			totalUpdates := metrics.TotalUpdatesBatched.Load()
			metrics.AverageBatchSize.Store(totalUpdates / batches)
		}
	}

	if reloaded {
		metrics.IndexReloadsDuringSetMapping.Add(1)
	}
}

func updateAtomicMax(target interface {
	Load() int64
	CompareAndSwap(old, new int64) bool
}, candidate int64) {
	for {
		current := target.Load()
		if candidate <= current {
			return
		}
		if target.CompareAndSwap(current, candidate) {
			return
		}
	}
}

// signalIndexUpdateCompletion signals completion of an index update request
func signalIndexUpdateCompletion(req *indexUpdateRequest, err error) {
	if req == nil {
		return
	}

	if req.opCallback != nil {
		duration := time.Since(req.startedAt)
		if err != nil {
			req.opCallback.OnError(req.operationID, err)
		} else {
			req.opCallback.OnComplete(req.operationID, map[string]any{
				"objectID": req.objectID,
				"hash":     req.hash,
			}, duration)
		}
	}

	if req.done != nil {
		req.done <- err
		close(req.done)
	}
}

func (iq *indexQueue) emitBatchEvent(ctx context.Context, projectRoot string, storageProvider CASFacade, batchSize int, duration time.Duration, status string, err error) {
	var listeners []ListingIndexBatchEventListener
	if iq.parentQueue != nil {
		listeners = iq.parentQueue.getListeners()
	}
	legacyCb := getListingIndexBatchEventCallback()

	for _, l := range listeners {
		l.OnListingIndexBatchEvent(ctx, projectRoot, storageProvider, iq.kind, batchSize, duration, status, err)
	}

	if legacyCb != nil {
		legacyCb(ctx, projectRoot, storageProvider, iq.kind, batchSize, duration, status, err)
	}
}

func (iq *indexQueue) dispatchBatchEvent(category, eventName string, batchSize int, duration time.Duration, status string, err error) {
	projectRoot := iq.getProjectRoot()
	if projectRoot == emptyValue {
		return
	}
	ctx := pkgctx.NewSystemContext()
	storage := iq.getStorage()
	goroutinelabels.NewGoroutine(category, eventName).
		StartSimple(func() {
			iq.emitBatchEvent(ctx, projectRoot, storage, batchSize, duration, status, err)
		})
}
