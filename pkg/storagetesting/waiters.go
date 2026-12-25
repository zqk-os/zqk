package storagetesting

import (
	"context"
	"sync"
	"sync/atomic"
	"time"
)

const defaultPollInterval = 10 * time.Millisecond

// WaitForCondition waits deterministically for a condition to become true.
// Returns true if condition became true, false if context was cancelled or timed out.
func WaitForCondition(ctx context.Context, condition func() bool, pollInterval time.Duration) bool {
	if condition == nil {
		return false
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if pollInterval <= 0 {
		pollInterval = defaultPollInterval
	}
	if condition() {
		return true
	}

	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return false
		case <-ticker.C:
			if condition() {
				return true
			}
		}
	}
}

// WaitForConditionWithTimeout waits for a condition with a timeout.
func WaitForConditionWithTimeout(ctx context.Context, condition func() bool, timeout, pollInterval time.Duration) bool {
	if ctx == nil {
		ctx = context.Background()
	}
	timeoutCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	return WaitForCondition(timeoutCtx, condition, pollInterval)
}

// CallbackWaiter provides deterministic waiting for callbacks to be invoked.
type CallbackWaiter struct {
	mu          sync.Mutex
	invocations atomic.Int64
	waiters     []chan struct{}
}

// NewCallbackWaiter creates a new callback waiter.
func NewCallbackWaiter() *CallbackWaiter {
	return &CallbackWaiter{
		waiters: make([]chan struct{}, 0),
	}
}

// Invoke marks that the callback was invoked.
func (cw *CallbackWaiter) Invoke() {
	count := cw.invocations.Add(1)
	cw.mu.Lock()
	defer cw.mu.Unlock()
	for _, ch := range cw.waiters {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
	_ = count
}

// Count returns the number of invocations.
func (cw *CallbackWaiter) Count() int64 {
	return cw.invocations.Load()
}

// HasWaiters reports whether at least one goroutine is currently waiting for an invocation.
func (cw *CallbackWaiter) HasWaiters() bool {
	cw.mu.Lock()
	defer cw.mu.Unlock()
	return len(cw.waiters) > 0
}

// WaitForInvocation waits for the callback to be invoked at least once.
func (cw *CallbackWaiter) WaitForInvocation(ctx context.Context, timeout time.Duration) bool {
	if cw.invocations.Load() > 0 {
		return true
	}

	timeoutCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	ch := make(chan struct{}, 1)
	cw.mu.Lock()
	cw.waiters = append(cw.waiters, ch)
	cw.mu.Unlock()

	if cw.invocations.Load() > 0 {
		return true
	}

	select {
	case <-ch:
		return true
	case <-timeoutCtx.Done():
		return false
	}
}

// WaitForCount waits for the callback to be invoked a specific number of times.
func (cw *CallbackWaiter) WaitForCount(ctx context.Context, count int64, timeout time.Duration) bool {
	timeoutCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	return WaitForCondition(
		timeoutCtx,
		func() bool { return cw.invocations.Load() >= count },
		defaultPollInterval,
	)
}

// AtomicCounter provides a thread-safe counter for callback tracking.
type AtomicCounter struct {
	value atomic.Int64
}

// NewAtomicCounter creates a new atomic counter.
func NewAtomicCounter() *AtomicCounter {
	return &AtomicCounter{}
}

// Increment increments the counter.
func (ac *AtomicCounter) Increment() {
	ac.value.Add(1)
}

// Get returns the current value.
func (ac *AtomicCounter) Get() int64 {
	return ac.value.Load()
}

// WaitForValue waits for the counter to reach a specific value.
func (ac *AtomicCounter) WaitForValue(ctx context.Context, value int64, timeout time.Duration) bool {
	timeoutCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	return WaitForCondition(
		timeoutCtx,
		func() bool { return ac.value.Load() >= value },
		defaultPollInterval,
	)
}

// EventCollector collects events and provides deterministic waiting.
type EventCollector struct {
	mu     sync.Mutex
	events []any
	notify chan struct{}
}

// NewEventCollector creates a new event collector.
func NewEventCollector() *EventCollector {
	return &EventCollector{
		events: make([]any, 0),
		notify: make(chan struct{}, 1),
	}
}

// Add adds an event to the collector.
func (ec *EventCollector) Add(event any) {
	ec.mu.Lock()
	defer ec.mu.Unlock()
	ec.events = append(ec.events, event)
	select {
	case ec.notify <- struct{}{}:
	default:
	}
}

// GetEvents returns all collected events.
func (ec *EventCollector) GetEvents() []any {
	ec.mu.Lock()
	defer ec.mu.Unlock()
	result := make([]any, len(ec.events))
	copy(result, ec.events)
	return result
}

// WaitForEvents waits for at least count events to be collected.
func (ec *EventCollector) WaitForEvents(ctx context.Context, count int, timeout time.Duration) bool {
	timeoutCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	for {
		ec.mu.Lock()
		currentCount := len(ec.events)
		ec.mu.Unlock()

		if currentCount >= count {
			return true
		}

		select {
		case <-ec.notify:
		case <-timeoutCtx.Done():
			return false
		}
	}
}

// WorkerStateTracker tracks worker state changes deterministically.
type WorkerStateTracker struct {
	mu     sync.RWMutex
	states map[string]bool
	notify chan string
}

// NewWorkerStateTracker creates a new worker state tracker.
func NewWorkerStateTracker() *WorkerStateTracker {
	return &WorkerStateTracker{
		states: make(map[string]bool),
		notify: make(chan string, 10),
	}
}

// SetState sets the state of a worker.
func (wst *WorkerStateTracker) SetState(workerID string, running bool) {
	wst.mu.Lock()
	defer wst.mu.Unlock()
	wst.states[workerID] = running
	select {
	case wst.notify <- workerID:
	default:
	}
}

// IsRunning checks if a worker is running.
func (wst *WorkerStateTracker) IsRunning(workerID string) bool {
	wst.mu.RLock()
	defer wst.mu.RUnlock()
	return wst.states[workerID]
}

// WaitForRunning waits for a worker to start running.
func (wst *WorkerStateTracker) WaitForRunning(ctx context.Context, workerID string, timeout time.Duration) bool {
	timeoutCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	return WaitForCondition(
		timeoutCtx,
		func() bool { return wst.IsRunning(workerID) },
		defaultPollInterval,
	)
}

// WaitForStopped waits for a worker to stop.
func (wst *WorkerStateTracker) WaitForStopped(ctx context.Context, workerID string, timeout time.Duration) bool {
	timeoutCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	return WaitForCondition(
		timeoutCtx,
		func() bool { return !wst.IsRunning(workerID) },
		defaultPollInterval,
	)
}
