package accumulator

import (
	"context"
	"sync"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
)

// WALSubscriber defines an accumulator that can tail the lifecycle WAL in the background.
type WALSubscriber interface {
	StartBackgroundWALSubscriber(ctx context.Context, updateCh chan<- struct{})
}

// WaitableWALSubscriber extends WALSubscriber with deterministic shutdown waiting
// so callers (daemons and tests) can drain background subscriber goroutines after
// canceling ctx and before closing the lifecycle WAL or removing temporary directories.
type WaitableWALSubscriber interface {
	WALSubscriber
	WaitBackgroundWALSubscribers()
}

// SubscriberFactory instantiates or attaches a WALSubscriber for a given project root.
type SubscriberFactory func(projectRoot string) WALSubscriber

var (
	registryMu sync.RWMutex
	registry   = make(map[string]SubscriberFactory)
)

// RegisterSubscriber registers an accumulator factory by name.
func RegisterSubscriber(name string, factory SubscriberFactory) {
	registryMu.Lock()
	defer registryMu.Unlock()
	registry[name] = factory
}

// UnregisterSubscriber removes a subscriber factory by name (used in tests for clean rollback).
func UnregisterSubscriber(name string) {
	registryMu.Lock()
	defer registryMu.Unlock()
	delete(registry, name)
}

// RegisteredSubscribers returns the names of all registered accumulator subscriber factories.
func RegisteredSubscribers() []string {
	registryMu.RLock()
	defer registryMu.RUnlock()
	names := make([]string, 0, len(registry))
	for name := range registry {
		names = append(names, name)
	}
	return names
}

// StartAllSubscribers starts background WAL subscribers for all registered accumulators.
func StartAllSubscribers(ctx context.Context, projectRoot string) []WALSubscriber {
	if projectRoot == "" || ctx == nil || ctx.Err() != nil {
		return nil
	}
	registryMu.RLock()
	defer registryMu.RUnlock()

	subscribers := make([]WALSubscriber, 0, len(registry))
	for _, factory := range registry {
		sub := factory(projectRoot)
		if sub != nil {
			sub.StartBackgroundWALSubscriber(ctx, nil)
			subscribers = append(subscribers, sub)
		}
	}
	return subscribers
}

// WaitAllSubscribers blocks until every waitable subscriber in subscribers has
// exited its background WAL subscriber goroutines. Nil slices, nil entries, and
// subscribers that do not implement WaitableWALSubscriber are ignored safely.
func WaitAllSubscribers(subscribers []WALSubscriber) {
	for _, sub := range subscribers {
		if sub == nil {
			continue
		}
		if waitable, ok := sub.(WaitableWALSubscriber); ok {
			waitable.WaitBackgroundWALSubscribers()
		}
	}
}

// StartTrackedWALSubscriber launches fn inside a labeled background goroutine
// tracked by wg, returning immediately when ctx is nil or already canceled.
func StartTrackedWALSubscriber(ctx context.Context, wg *sync.WaitGroup, label, description string, fn func()) {
	if ctx == nil || ctx.Err() != nil || fn == nil {
		return
	}
	if wg != nil {
		wg.Add(1)
	}
	goroutinelabels.NewGoroutine(label, description).StartSimple(func() {
		if wg != nil {
			defer wg.Done()
		}
		fn()
	})
}
