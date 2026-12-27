package validation

import (
	"context"

	"github.com/zqk-os/zqk/pkg/concurrency"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/strutil"
)

// InitiateShutdown implements QueueShutdownHandler
// Signals the validator to stop accepting new tasks
func (av *AsyncValidator) InitiateShutdown() error {
	var alreadyStopped bool
	if err := concurrency.RunInLockWithLogger(
		&av.mu,
		LockNameAsyncValidatorInitiateShutdown,
		lockLoggerSystem(),
		func() error {
			if !av.running {
				alreadyStopped = true
				return nil
			}
			return nil
		},
	); err != nil {
		logging.Fluent(av.logger).Error("Failed to initiate shutdown", err).Log()
	}

	if alreadyStopped {
		return nil // Already stopped
	}

	// Signal shutdown (prevents new tasks from being enqueued)
	select {
	case <-av.shutdown:
		// Already closed
	default:
		close(av.shutdown)
	}

	return nil
}

// Drain implements QueueShutdownHandler
// Processes all pending tasks and waits for workers to complete
func (av *AsyncValidator) Drain(ctx context.Context) error {
	if av.IsDrained() {
		return nil
	}

	if err := av.InitiateShutdown(); err != nil {
		return err
	}

	if av.IsDrained() {
		return nil
	}

	// Wait for workers with timeout (callback-based, timeout is fallback)
	drainComplete := make(chan struct{})

	// Use callback pattern: wait in goroutine, notify via channel
	drainBud := goroutinelabels.DefaultBudget()
	drainBuilder := goroutinelabels.NewGoroutine("async_validator_drain_wait", "waiting for async validator workers to drain").
		WithCleanup(func() {
			close(drainComplete)
		})
	if drainBud != nil {
		drainBuilder = drainBuilder.WithBudget(drainBud)
	}
	drainBuilder.StartWithContext(ctx, func(waitCtx context.Context) error {
		av.awaitWorkerSpawnBarrier("Failed to acquire worker barrier during drain")
		av.wg.Wait()
		return nil
	})

	select {
	case <-drainComplete:
		// All workers finished
		return nil
	case <-ctx.Done():
		// Timeout or context cancelled (timeout is fallback)
		return ctx.Err()
	}
}

// IsHexString reports whether s consists entirely of hexadecimal characters.
func IsHexString(s string) bool {
	if len(s) == 0 {
		return false
	}
	return strutil.IsHexDigits(s)
}

func isHexString(s string) bool {
	return IsHexString(s)
}

// IsDrained implements QueueShutdownHandler
func (av *AsyncValidator) IsDrained() bool {
	// Check if queue is empty and no workers are running
	return av.priorityQueue.Size() == 0 && av.activeWorkers.Load() == 0
}

// GetPendingCount implements QueueShutdownHandler
func (av *AsyncValidator) GetPendingCount() int64 {
	return int64(av.priorityQueue.Size())
}

// GetName implements QueueShutdownHandler
func (av *AsyncValidator) GetName() string {
	return "async_validator"
}

// IsCritical implements QueueShutdownHandler
// Validation is critical - we should drain before force shutdown
func (av *AsyncValidator) IsCritical() bool {
	return true
}
