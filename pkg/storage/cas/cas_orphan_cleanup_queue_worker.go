// Extracted from pkg/storage/cas/cas_orphan_cleanup_queue.go (BLI-CEF-STORAGE-DECOMPOSE-001).
package cas

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
)

// startWorker starts the background worker that processes cleanup operations in batches
// Implements "On-Demand Worker" pattern: wakes on work, shuts down after idle timeout
// Batches are processed when either:
//   - Batch size reaches casOrphanCleanupBatchSize (50 requests), or
//   - casOrphanCleanupBatchTimeout (2s) elapses since last enqueue (partial batch)
func (q *CASOrphanCleanupQueue) startWorker() {
	if q.closed.Load() || (q.ctx != nil && q.ctx.Err() != nil) {
		return
	}
	if !atomic.CompareAndSwapInt32(&q.workerRunning, 0, 1) {
		return
	}

	StorageLog(q.logger).Info(LogEventStorageCASOrphanWorkerStarting).Log()
	q.emitWorkerLifecycleEvent("start", ConstStreamWorkerStarted, 0, 0, 0, 0, nil)

	wg := q.wgManager.CreateGroupForGoroutine(ConstStreamCasOrphanCleanupWorker, ConstStreamCasOrphanCleanupWorker)
	goroutinelabels.NewGoroutine(ConstStreamCasOrphanCleanupWorker, ConstStreamProcessingOrphanedHashFileCleanupOperations).
		WithWaitGroup(wg).
		StartSimple(func() {
			if err := q.runOrphanWorkerLoop(q.ctx); err != nil && !errors.Is(err, context.Canceled) {
				StorageLog(q.logger).Warn(LogEventStorageCASOrphanWorkerStoppedIdle).WithError(err).Log()
			}
		})
}

func (q *CASOrphanCleanupQueue) runOrphanWorkerLoop(ctx context.Context) error {
	defer func() {
		atomic.StoreInt32(&q.workerRunning, 0)
		StorageLog(q.logger).Info(LogEventStorageCASOrphanWorkerStoppedIdle).Log()
		q.emitWorkerLifecycleEvent("complete", ConstStreamWorkerStopped, 0, 0, 0, 0, nil)
	}()

	batch := make([]*orphanCleanupRequest, 0, casOrphanCleanupBatchSize)
	batchTicker := time.NewTicker(casOrphanCleanupBatchTimeout)
	defer batchTicker.Stop()

	var idleTicker *time.Ticker
	var idleTickerC <-chan time.Time
	if casOrphanCleanupIdleTimeout > 0 {
		idleTicker = time.NewTicker(casOrphanCleanupIdleTimeout)
		defer idleTicker.Stop()
		idleTickerC = idleTicker.C
	}

	lastWorkTime := time.Now()
	for {
		if casOrphanCleanupIdleTimeout == 0 && len(q.queue) == 0 && len(batch) == 0 {
			StorageLog(q.logger).Debug(LogEventStorageCASOrphanWorkerIdleShutdown).
				IdleDuration("0s").
				Log()
			return nil
		}

		select {
		case <-ctx.Done():
			q.flushRemainingOrphanBatches(q.drainRemainingOrphanRequests(batch))
			return ctx.Err()
		case req := <-q.queue:
			lastWorkTime = time.Now()
			if idleTicker != nil {
				idleTicker.Reset(casOrphanCleanupIdleTimeout)
			}
			batch = q.drainAndMaybeFlushOrphanBatch(append(batch, req), batchTicker)
		case <-batchTicker.C:
			if len(batch) > 0 {
				lastWorkTime = time.Now()
				q.processBatch(batch)
				batch = batch[:0]
			}
		case <-idleTickerC:
			if q.handleOrphanWorkerIdleTick(len(batch), &lastWorkTime, idleTicker) {
				return nil
			}
		}
	}
}

func (q *CASOrphanCleanupQueue) drainAndMaybeFlushOrphanBatch(batch []*orphanCleanupRequest, batchTicker *time.Ticker) []*orphanCleanupRequest {
drainLoop:
	for len(batch) < casOrphanCleanupBatchSize {
		select {
		case next := <-q.queue:
			batch = append(batch, next)
		default:
			break drainLoop
		}
	}
	if len(batch) >= casOrphanCleanupBatchSize {
		q.processBatch(batch)
		batch = batch[:0]
	}
	batchTicker.Reset(casOrphanCleanupBatchTimeout)
	return batch
}

func (q *CASOrphanCleanupQueue) drainRemainingOrphanRequests(batch []*orphanCleanupRequest) []*orphanCleanupRequest {
	for {
		select {
		case req := <-q.queue:
			batch = append(batch, req)
		default:
			return batch
		}
	}
}

func (q *CASOrphanCleanupQueue) flushRemainingOrphanBatches(batch []*orphanCleanupRequest) {
	for start := 0; start < len(batch); start += casOrphanCleanupBatchSize {
		end := start + casOrphanCleanupBatchSize
		if end > len(batch) {
			end = len(batch)
		}
		q.processBatch(batch[start:end])
	}
}

func (q *CASOrphanCleanupQueue) handleOrphanWorkerIdleTick(batchLen int, lastWorkTime *time.Time, idleTicker *time.Ticker) bool {
	if len(q.queue) == 0 && batchLen == 0 {
		idleDuration := time.Since(*lastWorkTime)
		if idleDuration >= casOrphanCleanupIdleTimeout {
			StorageLog(q.logger).Debug(LogEventStorageCASOrphanWorkerIdleShutdown).
				IdleDuration(idleDuration.String()).
				Log()
			return true
		}
		if idleTicker != nil {
			idleTicker.Reset(casOrphanCleanupIdleTimeout - idleDuration)
		}
		return false
	}
	*lastWorkTime = time.Now()
	if idleTicker != nil {
		idleTicker.Reset(casOrphanCleanupIdleTimeout)
	}
	return false
}

// processBatch processes a batch of cleanup requests
// Creates audit events and records metrics for visibility
func (q *CASOrphanCleanupQueue) processBatch(batch []*orphanCleanupRequest) {
	if len(batch) == 0 {
		return
	}

	q.processedTotal.Add(int64(len(batch)))
	start := time.Now()
	successCount := 0
	failureCount := 0
	retryQueue := make([]*orphanCleanupRequest, 0)
	failedFiles := make([]string, 0)

	for _, req := range batch {
		if err := q.cleanupFile(req.filePath); err != nil {

			retries := atomic.LoadInt32(&req.retries)
			if retries < casOrphanCleanupMaxRetries {

				atomic.AddInt32(&req.retries, 1)
				retryQueue = append(retryQueue, req)
				failureCount++
				failedFiles = append(failedFiles, req.filePath)
			} else {

				failureCount++
				failedFiles = append(failedFiles, req.filePath)
			}
		} else {
			successCount++
		}
	}

	q.scheduleOrphanRetry(retryQueue)

	duration := time.Since(start)

	if q.metrics != nil {
		q.metrics.RecordOrphanCleanupBatch(duration, len(batch), successCount, failureCount)
	}

	if callback := getOrphanCleanupEventCallback(); callback != nil {
		q.emitBatchProcessingEvent(len(batch), successCount, failureCount, duration, failedFiles)
	} else {
		q.createCleanupBatchAuditEvent(len(batch), successCount, failureCount, duration, failedFiles)
	}
}

func (q *CASOrphanCleanupQueue) scheduleOrphanRetry(retryQueue []*orphanCleanupRequest) {
	if len(retryQueue) == 0 || q.closed.Load() || (q.ctx != nil && q.ctx.Err() != nil) {
		return
	}
	retryCount := min(len(retryQueue), 4)
	backoffDelay := time.Second
	for i := 1; i < retryCount; i++ {
		backoffDelay = min(backoffDelay*2, 10*time.Second)
	}

	goroutinelabels.NewGoroutine(ConstStreamCasOrphanCleanupRetry, fmt.Sprintf(ConstStreamRetryingIntFailedCleanupOperations, len(retryQueue))).
		StartSimple(func() {
			timer := time.NewTimer(backoffDelay)
			defer timer.Stop()
			if q.ctx != nil {
				select {
				case <-q.ctx.Done():
					return
				case <-timer.C:
				}
			} else {
				<-timer.C
			}
			for _, req := range retryQueue {
				if err := q.EnqueueCleanup(req.filePath); err != nil {
					StorageLog(q.logger).Warn(LogEventStorageCASOrphanRequeueFailed).
						Path(req.filePath).
						WithError(err).
						Log()
				}
			}
			StorageLog(q.logger).Debug(LogEventStorageCASOrphanRequeuedForRetry).
				Int("retry_count", len(retryQueue)).
				String("backoff_delay", backoffDelay.String()).
				Log()
		})
}

func (q *CASOrphanCleanupQueue) emitCleanupCoordinatorEvent(
	operationIDFormat, operationType, status, eventLabel string,
	batchSize, successCount, failureCount int,
	duration time.Duration,
	failedFiles []string,
) {
	callback := getOrphanCleanupEventCallback()
	projectRoot := q.GetProjectRoot()
	storage := q.GetStorage()
	if callback == nil || projectRoot == emptyValue || storage == nil {
		return
	}

	ctx := pkgctx.NewSystemContext()
	operationID := fmt.Sprintf(operationIDFormat, time.Now().Unix())

	goroutinelabels.NewGoroutine(ConstStreamOrphanCleanupCoordinatorEvent, eventLabel).
		StartSimple(func() {
			callback(
				ctx,
				projectRoot,
				storage,
				operationID,
				operationType,
				status,
				batchSize,
				successCount,
				failureCount,
				duration,
				failedFiles,
			)
		})
}

// emitBatchProcessingEvent emits a batch processing event via coordinator
// This provides unified observability through coordinator (logging, audit, metrics, operational)
// Skips emission for successful single-file cleanups to avoid log spam when orphans are produced one-at-a-time (e.g. trickle of CAS updates).
func (q *CASOrphanCleanupQueue) emitBatchProcessingEvent(
	batchSize, successCount, failureCount int,
	duration time.Duration,
	failedFiles []string,
) {
	if batchSize == 1 && failureCount == 0 {
		return
	}
	status := "complete"
	if failureCount > 0 {
		status = ConstStreamPartialFailure
	}
	q.emitCleanupCoordinatorEvent(
		ConstStreamOrphanCleanupBatchInt,
		ConstStreamOrphanCleanupBatch,
		status,
		ConstStreamEmittingBatchProcessingEventViaCoordinator,
		batchSize,
		successCount,
		failureCount,
		duration,
		failedFiles,
	)
}

// emitWorkerLifecycleEvent emits a worker lifecycle event via coordinator
func (q *CASOrphanCleanupQueue) emitWorkerLifecycleEvent(
	status, operationType string,
	batchSize, successCount, failureCount int,
	duration time.Duration,
	failedFiles []string,
) {
	q.emitCleanupCoordinatorEvent(
		ConstStreamOrphanCleanupWorkerInt,
		operationType,
		status,
		ConstStreamEmittingWorkerLifecycleEventViaCoordinator,
		batchSize,
		successCount,
		failureCount,
		duration,
		failedFiles,
	)
}

// createCleanupBatchAuditEvent creates an audit event for a cleanup batch
// This provides visibility into background cleanup operations
// NOTE: This is a fallback for when coordinator is not available
// When coordinator is available, events should flow through coordinator instead
func (q *CASOrphanCleanupQueue) createCleanupBatchAuditEvent(
	batchSize, successCount, failureCount int,
	duration time.Duration,
	failedFiles []string,
) {
	if batchSize == 1 && failureCount == 0 {
		return
	}

	projectRoot := q.GetProjectRoot()
	storage := q.GetStorage()
	secCtx := q.secCtx

	if projectRoot == emptyValue || storage == nil {
		return
	}

	ctx := pkgctx.NewSystemContext()

	if creator := GetAuditCreator(); creator != nil {
		creator(ctx, secCtx, projectRoot, storage, batchSize, successCount, failureCount, duration.Milliseconds(), failedFiles)
	}
}
