package cas

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/zqk-os/zqk/pkg/concurrency"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage/locknames"
)

// nilContext is a nil context for calls that intentionally pass or clear a nil context.
var nilContext context.Context

// canReuseQueue reports whether an existing per-kind queue should be reused.
// If a shared queue (SkipShutdownCoordinatorCheck == false) has a drained/cancelled
// per-kind queue while global process shutdown has NOT been initiated (e.g., an earlier
// FileObjectStorage.Shutdown() drained temp-dir state in the same test binary),
// getOrCreateQueue replaces it with a fresh live queue instead of failing subsequent callers.
func (q *ListingIndexWriteQueue) canReuseQueue(queue *indexQueue) bool {
	if queue == nil {
		return false
	}
	if !queue.isClosedOrClosing() && (queue.ctx == nil || queue.ctx.Err() == nil) {
		return true
	}
	if q.SkipShutdownCoordinatorCheck.Load() {
		return !queue.isClosedOrClosing()
	}
	coordinator := GlobalShutdownCoordinator
	return coordinator != nil && coordinator.IsShutdownInitiated()
}

func (q *ListingIndexWriteQueue) updateQueueDependencies(queue *indexQueue, cas CASIndexTarget) {
	normalizedCAS := normalizeCASIndexTarget(cas)
	if err := concurrency.RunInLockWithLogger(&queue.mu, locknames.LockNameListingIndexUpdateQueue, logging.GetLockLoggerFromProfile(string(pkgctx.ProfileSystem)), func() error {
		queue.cas = normalizedCAS
		if q.secCtx != nil {
			queue.secCtx = q.secCtx
		}
		return nil
	}); err != nil {
		logging.FluentEvent(logging.NewEventLogger(pkgctx.NewSystemContext())).Error(fmt.Sprintf(ConstStreamFailedToUpdateCasIndexQueueForKindStrValN, queue.kind, err), nil).Log()
	}
	// Lock-free updates using atomic.Value
	if projectRoot := q.GetProjectRoot(); projectRoot != emptyValue {
		queue.projectRoot.Store(projectRoot)
	}
	if storage := q.GetStorage(); storage != nil {
		queue.storage.Store(storage)
	}
}

// getOrCreateQueue gets or creates a queue for a specific kind
// Thread-safe
func (q *ListingIndexWriteQueue) getOrCreateQueue(kind string, cas CASIndexTarget) *indexQueue {
	normalizedCAS := normalizeCASIndexTarget(cas)
	var queue *indexQueue
	var exists bool
	if err := concurrency.RunInRLockWithLogger(&q.mu, locknames.LockNameListingIndexGetQueue, logging.GetLockLoggerFromProfile(string(pkgctx.ProfileSystem)), func() error {
		var ok bool
		queue, ok = q.queues[kind]
		exists = ok
		return nil
	}); err != nil {
		logging.FluentEvent(logging.NewEventLogger(pkgctx.NewSystemContext())).Error(fmt.Sprintf(ConstStreamFailedToGetCasIndexQueueForKindStrValN, kind, err), nil).Log()
	}

	if exists && q.canReuseQueue(queue) {
		// Update queue dependencies in case project root / CAS instance changed (common in tests).
		q.updateQueueDependencies(queue, normalizedCAS)
		return queue
	}

	// Need to create (or replace drained/cancelled) queue - acquire write lock
	var createdQueue *indexQueue
	var replacedExisting bool
	err := concurrency.RunInLockWithLogger(&q.mu, locknames.LockNameListingIndexCreateQueue, logging.GetLockLoggerFromProfile(string(pkgctx.ProfileSystem)), func() error {
		// Double-check after acquiring write lock (another goroutine might have created it)
		if existingQueue, ok := q.queues[kind]; ok && q.canReuseQueue(existingQueue) {
			createdQueue = existingQueue
			replacedExisting = true
			return nil
		}

		// Create new queue
		// Use project root and storage from parent queue if available (lock-free reads)
		projectRoot := q.GetProjectRoot()
		storageProvider := q.GetStorage()
		secCtx := q.secCtx

		// Use system context for queue initialization
		ctx, cancel := context.WithCancel(pkgctx.NewSystemContext()) //nolint:gosec // G118: cancel stored on indexQueue
		queueID := fmt.Sprintf(ConstStreamCasIndexQueueStrInt, kind, time.Now().UnixNano())
		createdQueue = &indexQueue{
			parentQueue: q,
			kind:        kind,
			queue:       make(chan *indexUpdateRequest, 1000), // Buffered channel for high concurrency
			flushReqCh:  make(chan struct{}, 1),
			closingCh:   make(chan struct{}),
			cas:         normalizedCAS,
			batchSize:   casIndexBatchSize,
			timeout:     casIndexBatchTimeout,
			// workerRunning starts at 0 (default for atomic.Int32) - Start with worker not running
			secCtx:    secCtx,
			ctx:       ctx,
			cancel:    cancel,
			wgManager: GlobalNewWaitGroupManager(),
			queueID:   queueID,
		}
		// Set projectRoot and storage using atomic.Value (lock-free)
		if projectRoot != emptyValue {
			createdQueue.projectRoot.Store(projectRoot)
		}
		if storageProvider != nil {
			createdQueue.storage.Store(storageProvider)
		}

		q.queues[kind] = createdQueue
		return nil
	})
	if err != nil {
		return nil
	}
	if createdQueue != nil {
		if replacedExisting {
			q.updateQueueDependencies(createdQueue, normalizedCAS)
		}
		// Wake worker if needed (on-demand pattern) - outside lock
		createdQueue.wakeWorkerIfNeeded()
		return createdQueue
	}
	// Queue was created by another goroutine - get it again
	return q.getOrCreateQueue(kind, normalizedCAS)
}

// EnqueueUpdate queues an index update for batched processing
// Returns immediately after queuing (file is already written)
// Thread-safe
// Wakes worker if needed (on-demand pattern)
// Returns error if shutdown has been initiated
func (q *ListingIndexWriteQueue) EnqueueUpdate(kind, objectID, hash string, cas CASIndexTarget) error {
	_, err := q.EnqueueInternalWithContext(nilContext, kind, objectID, hash, "", "", cas, nil, false, false)
	return err
}

// EnqueueUpdateWithCallback queues an update and signals completion via channel
// Thread-safe
// Wakes worker if needed (on-demand pattern)
func (q *ListingIndexWriteQueue) EnqueueUpdateWithCallback(kind, objectID, hash string, cas *CASStoreTarget) (<-chan error, error) {
	return q.EnqueueInternal(kind, objectID, hash, "", "", cas, nil, true, false)
}

// EnqueueUpdateWithOperationCallback queues an update and invokes the provided OperationCallback.
// bucketKey is from the bucket strategy at create time; empty means base dir.
func (q *ListingIndexWriteQueue) EnqueueUpdateWithOperationCallback(kind, objectID, hash, bucketKey string, cas *CASStoreTarget, opCallback concurrency.OperationCallback) (<-chan error, error) {
	return q.EnqueueInternal(kind, objectID, hash, bucketKey, "", cas, opCallback, true, false)
}

// EnqueueUpdateWithOperationCallbackAndCreatedAt queues an update with optional created_at (RFC3339) for high-volume kinds.
// Use when creating audit_event or metrics so the index can serve OldestIDs without a separate cache build.
func (q *ListingIndexWriteQueue) EnqueueUpdateWithOperationCallbackAndCreatedAt(kind, objectID, hash, bucketKey, createdAt string, cas *CASStoreTarget, opCallback concurrency.OperationCallback) (<-chan error, error) {
	return q.EnqueueInternal(kind, objectID, hash, bucketKey, createdAt, cas, opCallback, true, false)
}

// EnqueueRemove queues a remove of the objectID from the CAS index and waits for the queue to process it.
// Used by CAS Delete so the index update is serialized with any pending SetMapping and not overwritten.
// Returns a done channel; caller should FlushKind after enqueue to ensure the remove is persisted.
func (q *ListingIndexWriteQueue) EnqueueRemove(kind, objectID string, cas *CASStoreTarget) (<-chan error, error) {
	return q.EnqueueInternal(kind, objectID, "", "", "", cas, nil, true, true)
}

// EnqueueRemoveNoWait queues a remove without a completion channel. Used by BatchDelete so the caller
// can enqueue many removes then call FlushKind once instead of waiting per ID (avoids 5k waits + 5k FlushKind).
func (q *ListingIndexWriteQueue) EnqueueRemoveNoWait(kind, objectID string, cas *CASStoreTarget) error {
	_, err := q.EnqueueInternal(kind, objectID, "", "", "", cas, nil, false, true)
	return err
}

// EnqueueUpdateContext queues an index update with caller context awareness.
// It distinguishes caller context deadline/cancellation from genuine storage shutdown
// so an expired caller context on a live storage never reports "shutdown in progress".
func (q *ListingIndexWriteQueue) EnqueueUpdateContext(ctx context.Context, kind, objectID, hash string, cas CASIndexTarget) (<-chan error, error) {
	return q.EnqueueInternalWithContext(ctx, kind, objectID, hash, "", "", cas, nil, true, false)
}

// EnqueueInternal is the common implementation for enqueueing requests with optional completion channel and OperationCallback.
// createdAt is RFC3339 for high-volume kinds (enables OldestIDs); empty = not set.
func (q *ListingIndexWriteQueue) EnqueueInternal(kind, objectID, hash, bucketKey, createdAt string, cas *CASStoreTarget, opCallback concurrency.OperationCallback, wantDone bool, isRemove bool) (<-chan error, error) {
	return q.EnqueueInternalWithContext(nilContext, kind, objectID, hash, bucketKey, createdAt, cas, opCallback, wantDone, isRemove)
}

// EnqueueInternalWithContext enqueues an index update while distinguishing caller context
// expiration from genuine storage shutdown (GH-1370).
func (q *ListingIndexWriteQueue) EnqueueInternalWithContext(ctx context.Context, kind, objectID, hash, bucketKey, createdAt string, cas CASIndexTarget, opCallback concurrency.OperationCallback, wantDone bool, isRemove bool) (<-chan error, error) {
	if err := q.validateEnqueuePreconditions(ctx); err != nil {
		return nil, err
	}

	queue := q.getOrCreateQueue(kind, cas)
	req, done := buildIndexUpdateRequest(kind, objectID, hash, bucketKey, createdAt, opCallback, wantDone, isRemove)
	if err := enqueueIndexUpdateRequest(ctx, queue, req); err != nil {
		return nil, err
	}
	return done, nil
}

func (q *ListingIndexWriteQueue) validateEnqueuePreconditions(ctx context.Context) error {
	if ctx != nil && ctx.Err() != nil {
		if errors.Is(ctx.Err(), context.Canceled) {
			return errfmt.Errorf("command context cancelled before index update enqueue (write was not applied): %w", ctx.Err())
		}
		return errfmt.Errorf("command deadline exceeded before index update enqueue (write was not applied): %w", ctx.Err())
	}

	if !q.SkipShutdownCoordinatorCheck.Load() {
		coordinator := GlobalShutdownCoordinator
		if coordinator != nil && coordinator.IsShutdownInitiated() {
			return errfmt.Errorf(ConstStreamShutdownInProgressCannotEnqueueIndexUpdate)
		}
	}
	return nil
}

func buildIndexUpdateRequest(
	kind, objectID, hash, bucketKey, createdAt string,
	opCallback concurrency.OperationCallback,
	wantDone, isRemove bool,
) (*indexUpdateRequest, chan error) {
	callback := opCallback
	if callback == nil {
		callback = &concurrency.NoOpOperationCallback{}
	}
	opName := ConstStreamCasIndexUpdate
	if isRemove {
		opName = ConstStreamCasIndexRemove
	}
	operationID := fmt.Sprintf("%s_%s_%s_%d", opName, kind, objectID, time.Now().UnixNano())
	startedAt := time.Now()
	callback.OnStart(operationID, map[string]any{
		objects.FieldKeyKind: kind,
		"objectID":           objectID,
		"hash":               hash,
		"remove":             isRemove,
	})

	var done chan error
	if wantDone {
		done = make(chan error, 1)
	}
	req := &indexUpdateRequest{
		objectID:    objectID,
		hash:        hash,
		bucketKey:   bucketKey,
		createdAt:   createdAt,
		remove:      isRemove,
		done:        done,
		opCallback:  callback,
		operationID: operationID,
		startedAt:   startedAt,
	}
	return req, done
}

func enqueueIndexUpdateRequest(ctx context.Context, queue *indexQueue, req *indexUpdateRequest) error {
	var callerDone <-chan struct{}
	if ctx != nil {
		callerDone = ctx.Done()
	}
	var queueDone <-chan struct{}
	if queue.ctx != nil {
		queueDone = queue.ctx.Done()
	}
	closingCh := queue.ensureClosingCh()

	// Synchronize send with Shutdown() so closing queue.queue never panics a concurrent enqueue.
	// Only closed/closing reject here — queue.ctx cancellation (InitiateShutdown) stops workers
	// but must not fail enqueues when the coordinator check above was suppressed (ZQK_TEST_ROOT).
	queue.sendMu.RLock()
	if queue.isClosedOrClosing() {
		queue.sendMu.RUnlock()
		return errfmt.Errorf(ConstStreamShutdownInProgressCannotEnqueueIndexUpdate)
	}

	queue.pendingItems.Add(1)
	select {
	case queue.queue <- req:
		queue.enqueuedTotal.Add(1)
		queue.wakeWorkerLocked()
		queue.sendMu.RUnlock()
		return nil
	default:
		queue.wakeWorkerLocked()
		select {
		case queue.queue <- req:
			queue.enqueuedTotal.Add(1)
			queue.wakeWorkerLocked()
			queue.sendMu.RUnlock()
			return nil
		case <-closingCh:
			queue.pendingItems.Add(-1)
			queue.sendMu.RUnlock()
			return errfmt.Errorf(ConstStreamShutdownInProgressCannotEnqueueIndexUpdate)
		case <-queueDone:
			queue.pendingItems.Add(-1)
			queue.sendMu.RUnlock()
			return errfmt.Errorf(ConstStreamShutdownInProgressCannotEnqueueIndexUpdate)
		case <-callerDone:
			queue.pendingItems.Add(-1)
			queue.sendMu.RUnlock()
			if errors.Is(ctx.Err(), context.Canceled) {
				return errfmt.Errorf("command context cancelled while enqueueing index update: %w", ctx.Err())
			}
			return errfmt.Errorf("command deadline exceeded while enqueueing index update: %w", ctx.Err())
		}
	}
}
