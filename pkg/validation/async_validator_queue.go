package validation

import (
	"context"
	"fmt"
	"time"

	"github.com/zqk-os/zqk/pkg/concurrency"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// Enqueue adds validation tasks to the queue
// Optimization: Check cache first to avoid unnecessary work
// Returns true if object was found in cache (cache hit), false if enqueued (cache miss)
func (av *AsyncValidator) Enqueue(objectID, objectKind, filePath string, priority int) bool {
	// Check if shutdown has been initiated
	select {
	case <-av.shutdown:
		logging.Fluent(av.logger).Warn("Cannot enqueue validation task - validator is shutting down").
			String("object_id", objectID).
			Log()
		return false
	default:
		// Continue
	}
	if av.tryUseCachedState(objectID, objectKind, filePath) {
		return true
	}
	if av.enqueueNewTask(objectID, objectKind, filePath, priority) {
		return true // Already enqueued this run - treat as "no work" to avoid double-count
	}

	av.notifyWorkers() // Signal workers that tasks are available

	// Wake worker if needed (on-demand pattern)
	av.wakeWorkerIfNeeded()

	return false // Cache miss
}

func hasIntegrityIssues(issues []ValidationIssue) bool {
	for _, issue := range issues {
		if issue.Category == "integrity" {
			return true
		}
	}
	return false
}

func (av *AsyncValidator) tryUseCachedState(objectID, objectKind, filePath string) bool {
	state, ok := av.GetCachedState(objectID)
	if !ok {
		return false
	}
	integrityIssues := hasIntegrityIssues(state.Issues)
	blockingRefIssues := hasBlockingReferenceIssues(state.Issues)

	// Quick mtime check before expensive checksum computation.
	if info, err := fileutil.Stat(filePath); err == nil {
		if !info.ModTime().After(state.LastValidated) && !integrityIssues && !blockingRefIssues {
			av.sendProgressUpdate(objectID, objects.ObjectStatusCompleted)
			return true
		}
	}

	// File mtime changed or stat failed - verify with checksum.
	currentChecksum := av.computeChecksum(filePath)
	if state.Checksum != currentChecksum {
		return false
	}

	// Even if file checksum matches, re-validate when integrity issues, hash registry updates,
	// or blocking reference issues are present.
	hashRegistryUpdated := av.checkHashRegistryUpdated(objectKind, filePath, state.LastValidated)
	if !integrityIssues && !hashRegistryUpdated && !blockingRefIssues {
		av.sendProgressUpdate(objectID, objects.ObjectStatusCompleted)
		return true
	}
	return false
}

func (av *AsyncValidator) enqueueNewTask(objectID, objectKind, filePath string, priority int) bool {
	var alreadyEnqueued bool
	if err := concurrency.RunInLockWithLogger(
		&av.mu,
		LockNameAsyncValidatorEnqueue,
		lockLoggerSystem(),
		func() error {
			if av.enqueuedObjectIDs[objectID] {
				alreadyEnqueued = true
				return nil
			}
			av.enqueuedObjectIDs[objectID] = true
			task := &ValidationTask{
				ObjectID:   objectID,
				ObjectKind: objectKind,
				FilePath:   filePath,
				Priority:   priority,
				Checksum:   "", // Will be computed during validation
				EnqueuedAt: time.Now(),
				MaxRetries: 3,
			}
			av.priorityQueue.Enqueue(task)
			av.lastQueueSize = av.priorityQueue.Size()
			return nil
		},
	); err != nil {
		logging.Fluent(av.logger).Error("Failed to enqueue validation task", err).
			String("object_id", objectID).
			Log()
	}
	return alreadyEnqueued
}

// EnqueueBatch adds multiple validation tasks
// This is more efficient than calling Enqueue() multiple times as it:
// - Reduces lock contention (single lock acquisition for the batch)
// - Notifies workers once after the entire batch (instead of per-task)
// - Deduplicates by ObjectID (first occurrence wins) within batch and across all EnqueueBatch/Enqueue calls
func (av *AsyncValidator) EnqueueBatch(tasks []ValidationTask) {
	if len(tasks) == 0 {
		return
	}

	if err := concurrency.RunInLockWithLogger(
		&av.mu,
		LockNameAsyncValidatorEnqueueBatch,
		lockLoggerSystem(),
		func() error {
			for i := range tasks {
				if av.enqueuedObjectIDs[tasks[i].ObjectID] {
					continue
				}
				av.enqueuedObjectIDs[tasks[i].ObjectID] = true
				// Heap-copy task so queue holds its own copy. Caller reuses the slice (slice[:0] + append),
				// so storing &tasks[i] would make queue entries point at overwritten data and cause
				// the same object to be validated many times (Nth batch validated N times).
				taskCopy := &ValidationTask{
					ObjectID:   tasks[i].ObjectID,
					ObjectKind: tasks[i].ObjectKind,
					FilePath:   tasks[i].FilePath,
					Priority:   tasks[i].Priority,
					Checksum:   tasks[i].Checksum,
					EnqueuedAt: tasks[i].EnqueuedAt,
					MaxRetries: tasks[i].MaxRetries,
					RetryCount: tasks[i].RetryCount,
				}
				av.priorityQueue.Enqueue(taskCopy)
			}
			av.lastQueueSize = av.priorityQueue.Size()
			return nil
		},
	); err != nil {
		logging.Fluent(av.logger).Error("Failed to enqueue batch of validation tasks", err).
			Int("task_count", len(tasks)).
			Log()
	}

	// Notify workers once after batch is enqueued (more efficient than per-task)
	av.notifyWorkers()

	// Wake workers if needed (on-demand pattern)
	av.wakeWorkerIfNeeded()
}

// sendProgressUpdate sends a progress update for a cached/completed object
// This is used by batch enqueue optimization to send progress for cache hits
func (av *AsyncValidator) sendProgressUpdate(objectID string, status string) {
	av.sendProgress(ValidationProgress{
		Status:        status,
		CurrentObject: objectID,
	})
}

// GetProgress returns the progress channel
func (av *AsyncValidator) GetProgress() <-chan ValidationProgress {
	return av.progressChan
}

// GetContext returns the validator's context (cancelled when Stop() is called)
// This allows callers to detect when the validator is stopping
func (av *AsyncValidator) GetContext() context.Context {
	return av.ctx
}

// notifyWorkers signals workers that tasks are available
// Uses non-blocking send to avoid deadlocks if all workers are busy
func (av *AsyncValidator) notifyWorkers() {
	select {
	case av.taskAvailable <- struct{}{}:
		// Successfully notified workers
	default:
		// Channel already has notification (workers already aware)
		// This is fine - workers will check queue when they wake up
	}
}

// wakeWorkerIfNeeded starts a worker if there's work and we're under max workers
func (av *AsyncValidator) wakeWorkerIfNeeded() {
	// Check if we need to start a worker
	currentWorkers := int(av.activeWorkers.Load())
	if currentWorkers >= av.maxWorkers {
		return // Already at max workers
	}

	// Try to start a worker (atomic check-and-set)
	if err := concurrency.RunInLockWithLogger(
		&av.workerMu,
		LockNameAsyncValidatorStartWorker,
		lockLoggerSystem(),
		func() error {
			// Do not spawn new workers once shutdown or cancellation has started
			select {
			case <-av.shutdown:
				return nil
			default:
			}
			if av.ctx != nil {
				select {
				case <-av.ctx.Done():
					return nil
				default:
				}
			}

			// Double-check after acquiring lock
			currentWorkers = int(av.activeWorkers.Load())
			if currentWorkers >= av.maxWorkers {
				return nil
			}

			// Check if there's work to do
			if av.priorityQueue.Size() == 0 {
				return nil // No work available
			}

			// Start a new worker
			workerID := currentWorkers
			av.activeWorkers.Add(1)

			av.workerStates.Store(workerID, "starting")
			workerName := fmt.Sprintf("validation_worker_%d", workerID)
			workerPurpose := fmt.Sprintf("processing validation queue (worker %d)", workerID)
			queueBud := goroutinelabels.DefaultBudget()
			queueWorkerBuilder := goroutinelabels.NewGoroutine(workerName, workerPurpose).
				WithWaitGroup(&av.wg)
			if queueBud != nil {
				queueWorkerBuilder = queueWorkerBuilder.WithBudget(queueBud)
			}
			queueWorkerBuilder.StartWithContext(av.ctx, func(ctx context.Context) error {
				av.worker(workerID)
				return nil
			})
			return nil
		},
	); err != nil {
		logging.Fluent(av.logger).Error("Failed to start validation worker", err).Log()
	}
}
