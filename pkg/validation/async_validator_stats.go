package validation

import (
	"context"
	"sync"
	"time"

	"github.com/zqk-os/zqk/pkg/concurrency"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
)

// GetValidationStats returns statistics about validation state
// Note: stateCache and priorityQueue have their own internal mutexes, so no additional synchronization needed
func (av *AsyncValidator) GetValidationStats() (total, stale, withIssues, queueSize int) {
	total, stale, withIssues = av.stateCache.Count()
	queueSize = av.priorityQueue.Size()
	return
}

// GetPendingObjectIDs returns object IDs (and kind) still in the validation queue, for stuck diagnostics.
func (av *AsyncValidator) GetPendingObjectIDs() []string {
	return av.priorityQueue.SnapshotObjectIDs()
}

// GetWorkerCount returns the number of active worker goroutines
func (av *AsyncValidator) GetWorkerCount() int {
	return int(av.activeWorkers.Load())
}

// GetMaxWorkers returns the maximum number of workers
func (av *AsyncValidator) GetMaxWorkers() int {
	var maxWorkers int
	if err := concurrency.RunInRLockWithLogger(
		&av.mu,
		LockNameAsyncValidatorGetMaxWorkers,
		lockLoggerSystem(),
		func() error {
			maxWorkers = av.maxWorkers
			return nil
		},
	); err != nil {
		logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).Error("lock failed in GetMaxWorkers: %v\n", err).Log()
	}
	return maxWorkers
}

// WaitForValidationCompletion waits until the queue is drained and no validation work is in
// flight (dequeued, launching, or running). Safe to call concurrently with Enqueue and worker
// task launches. Returns false on timeout or when the validator context is cancelled.
func (av *AsyncValidator) WaitForValidationCompletion(timeout time.Duration) bool {
	waitCtx, waitCancel := context.WithTimeout(av.ctx, timeout)
	defer waitCancel()
	err := av.inFlight.waitUntil(waitCtx, func(inFlight int) bool {
		return inFlight == 0 && av.priorityQueue.Size() == 0
	})
	if err == nil {
		return true
	}
	logging.Fluent(av.logger).Debug("Timeout waiting for validation goroutines to complete").
		String("timeout", timeout.String()).
		Int("in_flight", av.inFlight.load()).
		Int("queue_size", av.priorityQueue.Size()).
		Int("active_goroutines", int(getActiveGoroutines())).
		Log()
	return false
}

// validationInFlight counts validation work from a worker's dequeue until the launched task
// exits. Unlike sync.WaitGroup, increments from zero may run concurrently with waiters, so
// completion and shutdown waits can overlap worker task launches. The zero value is ready to use.
type validationInFlight struct {
	mu    sync.Mutex
	cond  *sync.Cond
	count int
}

func (f *validationInFlight) condLocked() *sync.Cond {
	if f.cond == nil {
		f.cond = sync.NewCond(&f.mu)
	}
	return f.cond
}

func (f *validationInFlight) acquire() {
	f.mu.Lock()
	f.count++
	f.mu.Unlock()
}

func (f *validationInFlight) release() {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.count == 0 {
		panic("validation: in-flight release without matching acquire")
	}
	f.count--
	if f.count == 0 {
		f.condLocked().Broadcast()
	}
}

func (f *validationInFlight) load() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.count
}

// waitUntil blocks until ready(count) holds or ctx is done. ready runs with f.mu held and is
// re-evaluated after every wake, so state it reads must only shrink via paths that hold a token.
func (f *validationInFlight) waitUntil(ctx context.Context, ready func(inFlight int) bool) error {
	f.mu.Lock()
	cond := f.condLocked()
	f.mu.Unlock()
	return concurrency.WaitCondContext(ctx, cond, &f.mu, func() bool {
		return ready(f.count)
	})
}
