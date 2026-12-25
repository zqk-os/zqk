package testing

import "github.com/zqk-os/zqk/pkg/storagetesting"

// CallbackWaiter provides deterministic waiting for callbacks to be invoked.
type CallbackWaiter = storagetesting.CallbackWaiter

// AtomicCounter provides a thread-safe counter for callback tracking.
type AtomicCounter = storagetesting.AtomicCounter

// EventCollector collects events and provides deterministic waiting.
type EventCollector = storagetesting.EventCollector

// WorkerStateTracker tracks worker state changes deterministically.
type WorkerStateTracker = storagetesting.WorkerStateTracker

var (
	// NewCallbackWaiter creates a new callback waiter.
	NewCallbackWaiter = storagetesting.NewCallbackWaiter
	// NewAtomicCounter creates a new atomic counter.
	NewAtomicCounter = storagetesting.NewAtomicCounter
	// NewEventCollector creates a new event collector.
	NewEventCollector = storagetesting.NewEventCollector
	// NewWorkerStateTracker creates a new worker state tracker.
	NewWorkerStateTracker = storagetesting.NewWorkerStateTracker
)
