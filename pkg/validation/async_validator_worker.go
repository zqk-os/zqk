package validation

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/concurrency"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

var reBucketDateDir = regexp.MustCompile(`^(\d{4}-\d{2}(-\d{2})?|[a-z0-9])$`)

// validationTimeoutForKind returns the per-object validation timeout for a kind.
// Uses config from config/zqk.yaml validation.per_object_timeout (default_seconds, kind_overrides).
func validationTimeoutForKind(kind string) time.Duration {
	return GetGlobalValidationTimeoutConfig().TimeoutForKind(kind)
}

// awaitNestedValidation waits for the nested validate goroutine. On timeout it still
// blocks until done so the caller's semaphore cleanup cannot run while validate is in-flight.
func awaitNestedValidation(done <-chan struct{}, timeout <-chan struct{}) (timedOut bool) {
	select {
	case <-done:
		return false
	case <-timeout:
		<-done
		return true
	}
}

// semaphoreFullWaitTimeout is how long a worker waits to acquire the validation semaphore
// before assuming slots are stuck. With a large queue and ~NumCPU*2 slots, all slots can
// be busy for several seconds under normal load; use a longer timeout to avoid spurious warnings.
const semaphoreFullWaitTimeout = 15 * time.Second

// readValidationInput reads either a regular file path or a stream location path
// in the form "<segmentPath>::<offset>" and returns one JSON object payload.
func readValidationInput(path string) ([]byte, error) {
	sepIdx := strings.LastIndex(path, "::")
	if sepIdx < 0 {
		return fileutil.ReadFile(path)
	}

	segmentPath := path[:sepIdx]
	offsetStr := path[sepIdx+2:]
	offset, err := strconv.ParseInt(offsetStr, 10, 64)
	if err != nil {
		return fileutil.ReadFile(path)
	}

	f, err := fileutil.Open(segmentPath)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		return nil, err
	}

	var raw json.RawMessage
	dec := json.NewDecoder(f)
	if err := dec.Decode(&raw); err != nil {
		return nil, err
	}
	return decodeStreamValidationTimestamps(raw), nil
}

// streamValidationTimestampFields are stored as Unix seconds in stream segments.
// Storage reads decode them to RFC3339 strings, and validation must see the same
// logical value or it reports a datatype mismatch for valid stream records.
var streamValidationTimestampFields = []string{
	"created_at", "updated_at",
	"window_start", "window_end", "first_seen", "last_seen",
	"aggregation_window_start", "aggregation_window_end",
}

func decodeStreamValidationTimestamps(raw []byte) []byte {
	var record map[string]any
	if err := json.Unmarshal(raw, &record); err != nil || record == nil {
		return raw
	}
	changed := false
	for _, key := range streamValidationTimestampFields {
		value, ok := record[key]
		if !ok {
			continue
		}
		seconds, ok := value.(float64)
		if !ok {
			continue
		}
		record[key] = time.Unix(int64(seconds), 0).UTC().Format(time.RFC3339)
		changed = true
	}
	if !changed {
		return raw
	}
	decoded, err := json.Marshal(record)
	if err != nil {
		return raw
	}
	return decoded
}

// worker is the validation worker goroutine
// Implements on-demand pattern: processes work, then shuts down after idle timeout
func (av *AsyncValidator) worker(id int) {
	goroutineID := getGoroutineID()
	incrementActiveGoroutines()
	processedCount, failedCount := 0, 0
	startTime := time.Now()
	idleStartTime := time.Now()

	defer func() {
		av.activeWorkers.Add(-1)
		decrementActiveGoroutines()
		av.workerStates.Delete(id)

		av.emitWorkerLifecycleEvent(id, LockNameAsyncValidatorWorkerShutdownGetRoot, "worker_shutdown", "stopped", processedCount, failedCount, time.Since(startTime))

		logging.Fluent(av.logger).Debug("Worker stopped").
			WorkerID(id).
			GoroutineID(int(goroutineID)).
			ActiveGoroutines(int(getActiveGoroutines())).
			Log()
	}()

	av.workerStates.Store(id, "running")
	logging.Fluent(av.logger).Debug("Worker started").
		WorkerID(id).
		GoroutineID(int(goroutineID)).
		ActiveGoroutines(int(getActiveGoroutines())).
		Log()

	av.emitWorkerLifecycleEvent(id, LockNameAsyncValidatorWorkerGetProjectRoot, "worker_start", "started", 0, 0, 0)

	for {
		select {
		case <-av.ctx.Done():
			av.workerStates.Store(id, "stopping")
			logging.Fluent(av.logger).Info("Worker stopping (ctx done)").
				WorkerID(id).
				GoroutineID(int(goroutineID)).
				ActiveGoroutines(int(getActiveGoroutines())).
				Log()
			return
		case <-av.shutdown:
			av.workerStates.Store(id, "stopping")
			logging.Fluent(av.logger).Info("Worker stopping (shutdown signal)").
				WorkerID(id).
				GoroutineID(int(goroutineID)).
				Log()
			return
		default:
			logging.Fluent(av.logger).Debug("Worker dequeuing task").WorkerID(id).Log()
			av.workerStates.Store(id, "dequeuing")

			task := av.dequeueNextTask()
			if task == nil {
				var shouldStop bool
				task, shouldStop = av.waitForTaskOrIdle(id, idleStartTime, startTime, processedCount, failedCount)
				if shouldStop {
					return
				}
				if task == nil {
					continue
				}
			}

			// Reset idle timer when we get work
			idleStartTime = time.Now()

			av.workerStates.Store(id, fmt.Sprintf("launching:%s", task.ObjectID))
			taskCopy := *task

			// Acquire semaphore slot with timeout to prevent indefinite blocking.
			// Foreign host CPU (AV, other tenants) can refuse extra slots; self-heat does not
			// bounce a held slot (TDE-CEF-HOST-CPU-BACKPRESSURE-001).
			held, timedOut := av.holdHostAwareValidationSlot(taskCopy.ObjectID)
			if timedOut {
				av.handleSemaphoreFull(taskCopy)
				av.inFlight.release()
				failedCount++
				continue
			}
			if !held {
				av.inFlight.release()
				return
			}

			av.launchValidationTask(taskCopy)
		}
	}
}

func (av *AsyncValidator) emitWorkerLifecycleEvent(id int, lockName, eventName, status string, processedCount, failedCount int, elapsed time.Duration) {
	callback := getValidationLifecycleEventCallback()
	if callback == nil || av.projectRoot == emptyValue {
		return
	}
	var projectRoot string
	if err := concurrency.RunInRLockWithLogger(
		&av.mu,
		lockName,
		lockLoggerSystem(),
		func() error {
			projectRoot = av.projectRoot
			return nil
		},
	); err != nil {
		logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).
			Error(fmt.Sprintf("lock failed in %s callback", eventName), err).Log()
	}
	callback(
		av.ctx,
		projectRoot,
		nil, // Storage provider not available in validation package
		fmt.Sprintf("worker_%d", id),
		eventName,
		status,
		int(av.activeWorkers.Load()),
		processedCount,
		failedCount,
		elapsed,
	)
}

func (av *AsyncValidator) dequeueNextTask() *ValidationTask {
	var wasNonEmpty bool
	if err := concurrency.RunInLockWithLogger(
		&av.mu,
		LockNameAsyncValidatorWorkerCheckQueueEmpty,
		lockLoggerSystem(),
		func() error {
			wasNonEmpty = av.lastQueueSize > 0
			return nil
		},
	); err != nil {
		logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).
			Error("lock failed in queue empty check: %v\n", err).Log()
	}

	task := av.dequeueInFlight()
	queueSizeAfter := av.priorityQueue.Size()

	var qCallback func()
	if err := concurrency.RunInLockWithLogger(
		&av.mu,
		LockNameAsyncValidatorWorkerUpdateQueueSize,
		lockLoggerSystem(),
		func() error {
			av.lastQueueSize = queueSizeAfter
			qCallback = av.queueEmptyCallback
			return nil
		},
	); err != nil {
		logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).
			Error("lock failed in queue size update: %v\n", err).Log()
	}

	if wasNonEmpty && queueSizeAfter == 0 && qCallback != nil {
		qCallback()
	}
	return task
}

// dequeueInFlight removes the next task while holding an in-flight token, so completion waits
// never see an empty queue with zero in-flight work between dequeue and launch. When a task is
// returned the caller owns the token and must hand it to launchValidationTask or release it.
func (av *AsyncValidator) dequeueInFlight() *ValidationTask {
	av.inFlight.acquire()
	task := av.priorityQueue.Dequeue()
	if task == nil {
		av.inFlight.release()
	}
	return task
}

func (av *AsyncValidator) waitForTaskOrIdle(id int, idleStartTime, startTime time.Time, processedCount, failedCount int) (*ValidationTask, bool) {
	idleDuration := time.Since(idleStartTime)
	if idleDuration >= asyncValidatorIdleTimeout {
		logging.Fluent(av.logger).Info("Validation worker shutting down due to idle timeout").
			WorkerID(id).
			IdleDuration(idleDuration.String()).
			ProcessedCount(processedCount).
			FailedCount(failedCount).
			Log()
		av.emitWorkerLifecycleEvent(id, LockNameAsyncValidatorWorkerIdleShutdownGetRoot, "worker_idle_shutdown", "idle_shutdown", processedCount, failedCount, time.Since(startTime))
		return nil, true
	}

	av.workerStates.Store(id, "waiting")
	checkTimer := time.NewTimer(asyncValidatorCheckInterval)
	select {
	case <-av.ctx.Done():
		checkTimer.Stop()
		return nil, true
	case <-av.shutdown:
		checkTimer.Stop()
		return nil, true
	case <-av.taskAvailable:
		checkTimer.Stop()
		return av.dequeueInFlight(), false
	case <-checkTimer.C:
		return nil, false
	}
}

func (av *AsyncValidator) handleSemaphoreFull(taskCopy ValidationTask) {
	queueSize := av.priorityQueue.Size()
	shouldWarn := true
	if err := concurrency.RunInLockWithLogger(
		&av.mu,
		LockNameAsyncValidatorSemaphoreFullSample,
		lockLoggerSystem(),
		func() error {
			shouldWarn = semaphoreFullShouldWarn(av.lastSemaphoreFullQueueSize, queueSize)
			av.lastSemaphoreFullQueueSize = queueSize
			return nil
		},
	); err != nil {
		logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).
			Error("Failed to sample semaphore-full queue size", err).Log()
	}

	logSemaphoreFull := func(e *logging.FluentEntry) {
		e.ObjectID(taskCopy.ObjectID).
			QueueSize(queueSize).
			SemaphoreCapacity(cap(av.validationSemaphore)).
			WaitTime(semaphoreFullWaitTimeout.String()).
			Log()
	}
	if shouldWarn {
		logSemaphoreFull(logging.Fluent(av.logger).Warn("Semaphore full, validation goroutines may be stuck"))
	} else {
		logSemaphoreFull(logging.Fluent(av.logger).Debug("Semaphore full, validation goroutines may be stuck"))
	}

	if shouldWarn && av.eventCallback != nil {
		av.eventCallback("semaphore_full", taskCopy.ObjectID,
			fmt.Sprintf("Semaphore full (capacity: %d), validation goroutines may be stuck", cap(av.validationSemaphore)),
			map[string]any{
				"queue_size": queueSize, "semaphore_capacity": cap(av.validationSemaphore),
			}, "high")
	}

	av.priorityQueue.Enqueue(&taskCopy)
	av.notifyWorkers()
}

// launchValidationTask takes ownership of the caller's in-flight token. Pre-cleanup releases it
// on every goroutine exit, including an early return when av.ctx is already cancelled.
func (av *AsyncValidator) launchValidationTask(taskCopy ValidationTask) {
	validationGoroutineName := fmt.Sprintf("validation_task_%s", taskCopy.ObjectID)
	validationGoroutinePurpose := fmt.Sprintf("validating %s (%s)", taskCopy.ObjectID, taskCopy.ObjectKind)
	valBud := goroutinelabels.DefaultBudget()
	valBuilder := goroutinelabels.NewGoroutine(validationGoroutineName, validationGoroutinePurpose).
		WithPreCleanup(av.inFlight.release).
		WithCleanup(func() {
			<-av.validationSemaphore // Release semaphore slot
		})
	if valBud != nil {
		valBuilder = valBuilder.WithBudget(valBud)
	}
	valBuilder.StartWithContext(av.ctx, func(ctx context.Context) error {
		av.executeValidationTask(ctx, taskCopy)
		return nil
	})
}

func (av *AsyncValidator) executeValidationTask(_ context.Context, taskCopy ValidationTask) {
	incrementActiveGoroutines()
	defer decrementActiveGoroutines()

	var resCallback ResultCallback
	var validationFunc ValidationFunc
	if err := concurrency.RunInRLockWithLogger(
		&av.mu,
		LockNameAsyncValidatorWorkerGetCallbacks,
		lockLoggerSystem(),
		func() error {
			resCallback = av.resultCallback
			validationFunc = av.validationFunc
			return nil
		},
	); err != nil {
		logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).
			Error("lock failed in getting callbacks: %v\n", err).Log()
	}

	logging.Fluent(av.logger).Debug("Validating object").
		String("object_id", taskCopy.ObjectID).
		String("object_kind", taskCopy.ObjectKind).
		Log()

	data, readErr, err := av.readValidationInputWithCASFallback(&taskCopy)
	var state *ValidationState
	var isTimeoutError bool
	if err == nil && readErr == nil {
		state, err, isTimeoutError = av.runNestedValidation(taskCopy, data, validationFunc)
	}

	if err != nil {
		av.handleValidationFailure(taskCopy, err, readErr != nil, isTimeoutError, resCallback)
		return
	}

	// Store in cache only for kinds we persist (skip high-volume/ephemeral to avoid unbounded growth)
	if ShouldCacheValidationState(state.ObjectKind) {
		av.stateCache.Set(state)
	}

	if resCallback != nil {
		resCallback(state, nil)
	}

	av.sendProgress(ValidationProgress{
		Status:        objects.ObjectStatusCompleted,
		CurrentObject: taskCopy.ObjectID,
	})
}

func (av *AsyncValidator) readValidationInputWithCASFallback(taskCopy *ValidationTask) ([]byte, error, error) {
	data, readErr := readValidationInput(taskCopy.FilePath)
	if readErr == nil {
		return data, nil, nil
	}

	var err error
	filename := filepath.Base(taskCopy.FilePath)
	isCASFile := len(filename) == 69 && strings.HasSuffix(filename, ".yaml") && isHexString(filename[:64])

	if isCASFile && strings.Contains(readErr.Error(), "no such file or directory") {
		if resolvedData, resolvedOK := av.resolveMissingCASBlob(taskCopy, filename); resolvedOK {
			return resolvedData, nil, nil
		}
		logging.Fluent(av.logger).Warn("Missing CAS file detected - stale index entry").
			String("object_id", taskCopy.ObjectID).
			String("object_kind", taskCopy.ObjectKind).
			String("file_path", taskCopy.FilePath).
			String("note", "CAS index entry exists but hash file is missing - recovery needed").
			Log()
		err = errfmt.Errorf("Missing CAS file detected: stale index entry for object %s (%s)", taskCopy.ObjectID, "CAS index entry exists but hash file is missing - recovery needed")
	}

	if err == nil {
		err = errfmt.Newf("failed to read file").Wrap(readErr)
	}
	if av.eventCallback != nil {
		av.eventCallback("file_read_error", taskCopy.ObjectID,
			fmt.Sprintf("Failed to read file: %s", taskCopy.FilePath),
			map[string]any{
				objects.FieldKeyFilePath: taskCopy.FilePath,
				"error":                  readErr.Error(),
			}, "medium")
	}
	return nil, readErr, err
}

func (av *AsyncValidator) resolveMissingCASBlob(taskCopy *ValidationTask, filename string) ([]byte, bool) {
	if av.projectRoot == emptyValue {
		return nil, false
	}
	dirName := objects.GetDirectoryFromKind(taskCopy.ObjectKind)
	if dirName == emptyValue {
		return nil, false
	}
	kindDir := datacell.CellCASPrimaryDir(av.projectRoot, dirName)

	// Check the main kindDir first (pre-bucketing legacy location)
	legacyPath := filepath.Join(kindDir, filename)
	if _, sErr := fileutil.Stat(legacyPath); sErr == nil {
		if resolvedData, rErr := fileutil.ReadFile(legacyPath); rErr == nil {
			taskCopy.FilePath = legacyPath
			return resolvedData, true
		}
	}

	if entries, eErr := fileutil.ReadDir(kindDir); eErr == nil {
		for _, entry := range entries {
			if !entry.IsDir() || !reBucketDateDir.MatchString(entry.Name()) {
				continue
			}
			candidate := filepath.Join(kindDir, entry.Name(), filename)
			if _, sErr := fileutil.Stat(candidate); sErr == nil {
				if resolvedData, rErr := fileutil.ReadFile(candidate); rErr == nil {
					taskCopy.FilePath = candidate
					return resolvedData, true
				}
			}
		}
	}

	// Object-id-cache / discovery may still name a deleted hash after update.
	// Prefer the live listing-index mapping before blaming CAS.
	if livePath, liveData, ok := readLiveCASBlobFromIndex(kindDir, taskCopy.ObjectKind, taskCopy.ObjectID); ok {
		taskCopy.FilePath = livePath
		return liveData, true
	}
	return nil, false
}

func (av *AsyncValidator) runNestedValidation(taskCopy ValidationTask, data []byte, validationFunc ValidationFunc) (*ValidationState, error, bool) {
	validationTimeout := validationTimeoutForKind(taskCopy.ObjectKind)
	validationCtx, validationCancel := context.WithTimeout(av.ctx, validationTimeout)
	defer validationCancel()

	// Nested goroutine so a ctx-ignoring validate (blocking I/O) can still trip
	// the fail-fast budget for progress while keeping the semaphore held until it returns.
	var valState *ValidationState
	var valErr error
	doneChan := make(chan struct{})

	goroutinelabels.NewGoroutine("validation_nested", "per-object validateObjectWithFunc").
		StartSimple(func() {
			defer close(doneChan)
			valState, valErr = av.validateObjectWithFunc(validationCtx, taskCopy.ObjectID, taskCopy.ObjectKind, taskCopy.FilePath, data, validationFunc)
		})

	if !awaitNestedValidation(doneChan, validationCtx.Done()) {
		return valState, valErr, false
	}
	return av.resolveTimedOutValidation(taskCopy, validationTimeout, valState, valErr)
}

func (av *AsyncValidator) resolveTimedOutValidation(taskCopy ValidationTask, validationTimeout time.Duration, valState *ValidationState, valErr error) (*ValidationState, error, bool) {
	// Under fan-out load the 5s budget can fire on objects that already validated cleanly.
	// Prefer a finished result, then prior cache, then error.
	if valState != nil && valErr == nil {
		return valState, nil, false
	}
	if prev, ok := av.GetCachedState(taskCopy.ObjectID); ok && isReusablePriorValidationState(prev) {
		logging.Fluent(av.logger).Info("validation timed out; retaining prior non-blocking cached state").
			String("object_id", taskCopy.ObjectID).
			String("file_path", taskCopy.FilePath).
			String("timeout", validationTimeout.String()).
			Log()
		return prev, nil, false
	}
	err := errfmt.Errorf("validation timeout after %s for %s", validationTimeout, taskCopy.ObjectID)
	logging.Fluent(av.logger).Warn("Validation timeout - validation function may be stuck").
		String("object_id", taskCopy.ObjectID).
		String("file_path", taskCopy.FilePath).
		String("timeout", validationTimeout.String()).
		Log()
	// CRITICAL: Always send progress update on timeout to unblock progress drain.
	if !av.sendProgress(ValidationProgress{
		Status:        objects.ObjectStatusError,
		CurrentObject: taskCopy.ObjectID,
		Errors:        []string{err.Error()},
	}) {
		logging.Fluent(av.logger).Debug("Progress channel full on timeout, skipping update").
			String("object_id", taskCopy.ObjectID).
			Log()
	}
	return nil, err, true
}

func (av *AsyncValidator) handleValidationFailure(taskCopy ValidationTask, err error, isFileReadError, isTimeoutError bool, resCallback ResultCallback) {
	logging.Fluent(av.logger).Error("Validation failed", err).
		String("object_id", taskCopy.ObjectID).
		String("object_kind", taskCopy.ObjectKind).
		String("file_path", taskCopy.FilePath).
		Log()

	// Only retry transient validation errors (not file read or timeout)
	if !isFileReadError && !isTimeoutError && taskCopy.RetryCount < taskCopy.MaxRetries {
		retryCount := taskCopy.RetryCount + 1
		retryTask := taskCopy
		retryTask.RetryCount = retryCount
		av.priorityQueue.Enqueue(&retryTask)
		av.notifyWorkers()
		logging.Fluent(av.logger).Debug("Retrying validation").
			String("object_id", taskCopy.ObjectID).
			Int("retry_count", retryCount).
			Log()
		return
	}

	if resCallback != nil {
		resCallback(nil, err)
	}
	av.sendProgress(ValidationProgress{
		Status:        objects.ObjectStatusError,
		CurrentObject: taskCopy.ObjectID,
		Errors:        []string{err.Error()},
	})
}
