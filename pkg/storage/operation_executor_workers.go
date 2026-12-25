package storage

import (
	"context"
	"fmt"
	"time"

	"github.com/zqk-os/zqk/pkg/concurrency"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/storage/locknames"
)

// wakeWorkerIfNeeded starts a worker if there's work and we're under max workers
// Note: This should NOT be called while holding the queue lock to avoid deadlocks
func (e *OperationExecutor) wakeWorkerIfNeeded() {
	// Check if we need to start a worker
	currentWorkers := int(e.activeWorkers.Load())
	if currentWorkers >= e.maxWorkers {
		return // Already at max workers
	}
	var err_swallow_100 = concurrency.RunInLockWithLogger(&e.workerMu, locknames.LockNameOperationExecutorWakeWorker, logging.GetLockLoggerFromProfile(string(pkgctx.ProfileSystem)), func() error {

		if ctxErr := e.ctx.Err(); e.stopping.Load() || ctxErr != nil {
			logging.LogSwallowedError(ctxErr)
			return nil
		}
		currentWorkers = int(e.activeWorkers.Load())
		if currentWorkers >= e.maxWorkers {
			return nil
		}
		if e.queue.Peek() == nil {
			return nil
		}
		workerID := currentWorkers
		e.activeWorkers.Add(1)
		callback := getOperationExecutorEventCallback()
		if callback != nil && e.projectRoot != emptyValue {
			callback(
				e.ctx,
				e.projectRoot,
				e.storage,
				fmt.Sprintf("worker_%d", workerID),
				"worker_start",
				"started",
				int(e.activeWorkers.Load()),
				0,
				0,
				0,
			)
		}
		e.wgManager.Add(ConstMiscOperationExecutorWorkers, 1)
		workerIDForGoroutine := workerID
		execBud := goroutinelabels.DefaultBudget()
		execWorkerBuilder := goroutinelabels.NewGoroutine(fmt.Sprintf(ConstMiscOperationExecutorWorkerD, workerIDForGoroutine),
			fmt.Sprintf(ConstMiscProcessingOperationsWorkerD, workerIDForGoroutine)).
			WithWaitGroup(e.wgManager.GetGroup(ConstMiscOperationExecutorWorkers))
		if execBud != nil {
			execWorkerBuilder = execWorkerBuilder.WithBudget(execBud)
		}
		execWorkerBuilder.StartWithContext(e.ctx, func(ctx context.Context) error {
			defer e.wgManager.Done(ConstMiscOperationExecutorWorkers)
			e.worker(workerIDForGoroutine)
			return nil
		})
		return nil
	})
	if err_swallow_100 !=

		// worker processes operations from the queue
		// Implements on-demand pattern: processes work, then shuts down after idle timeout
		nil {
		logging.LogSwallowedError(err_swallow_100)
	}
}

func (e *OperationExecutor) worker(workerID int) {
	defer func() {
		e.activeWorkers.Add(-1)
		// Note: wg.Done() is called by goroutinelabels.WithWaitGroup() on goroutine exit
		// Do NOT call e.wg.Done() here - it would cause a double Done() and negative WaitGroup counter panic
		e.emitWorkerLifecycleEvent(workerID, ConstMiscWorkerShutdown, "stopped", 0, 0, 0)
	}()

	startTime := time.Now()
	idleStartTime := startTime
	var processedCount, failedCount int

	for {
		select {
		case <-e.ctx.Done():
			return
		default:
			op := e.queue.Dequeue()
			if op == nil {
				if e.handleWorkerIdleShutdown(workerID, startTime, idleStartTime, processedCount, failedCount) {
					return
				}
				if !e.waitWorkerPollInterval() {
					return
				}
				continue
			}

			idleStartTime = time.Now()
			if e.processWorkerOperation(op) {
				processedCount++
				e.wakeWorkerIfNeeded()
			} else {
				failedCount++
			}
		}
	}
}

func (e *OperationExecutor) emitWorkerLifecycleEvent(
	workerID int,
	eventType, status string,
	processedCount, failedCount int,
	duration time.Duration,
) {
	callback := getOperationExecutorEventCallback()
	if callback == nil || e.projectRoot == emptyValue {
		return
	}
	callback(
		e.ctx,
		e.projectRoot,
		e.storage,
		fmt.Sprintf("worker_%d", workerID),
		eventType,
		status,
		int(e.activeWorkers.Load()),
		processedCount,
		failedCount,
		duration,
	)
}

func (e *OperationExecutor) handleWorkerIdleShutdown(
	workerID int,
	startTime, idleStartTime time.Time,
	processedCount, failedCount int,
) bool {
	idleDuration := time.Since(idleStartTime)
	if idleDuration < operationExecutorIdleTimeout {
		return false
	}
	StorageLog(e.logger.Logger()).Info(LogEventStorageOperationExecutorWorkerIdleShutdownInfo).
		WorkerID(workerID).
		IdleDuration(idleDuration.String()).
		ProcessedCount(processedCount).
		FailedCount(failedCount).
		Log()
	e.emitWorkerLifecycleEvent(workerID, ConstMiscWorkerIdleShutdown, "idle_shutdown", processedCount, failedCount, time.Since(startTime))
	return true
}

func (e *OperationExecutor) waitWorkerPollInterval() bool {
	select {
	case <-e.ctx.Done():
		return false
	case <-time.After(operationExecutorCheckInterval):
		return true
	}
}

func (e *OperationExecutor) processWorkerOperation(op *Operation) bool {
	if err := e.executeOperationWithTimeout(op); err != nil {
		if op.CanRetry() {
			op.IncrementRetry()
			logging.LogSwallowedError(e.queue.UpdateStatus(op, StatusRetrying))
			logging.LogSwallowedError(e.queue.Enqueue(op))
			if e.queue.notifier != nil {
				logging.LogSwallowedError(e.queue.notifier.NotifyError(op, errfmt.Errorf("operation failed, retrying (attempt %d/%d): %w", op.RetryCount, op.MaxRetries, err)))
			}
			return false
		}
		op.SetError(err)
		logging.LogSwallowedError(e.queue.UpdateStatus(op, StatusFailed))
		if e.queue.notifier != nil {
			logging.LogSwallowedError(e.queue.notifier.NotifyError(op, err))
		}
		return false
	}

	if err := e.queue.UpdateStatus(op, StatusCompleted); err != nil {
		logging.LogSwallowedError(err)
	}
	if e.queue.notifier != nil {
		logging.LogSwallowedError(e.queue.notifier.NotifyProgress(op, 100, fmt.Sprintf(ConstMiscCompletedSOperationOnS, op.Type, op.ObjectID)))
		logging.LogSwallowedError(e.queue.notifier.NotifyCompletion(op))
	}
	return true
}
