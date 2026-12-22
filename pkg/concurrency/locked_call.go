package concurrency

import "sync"

// DoLocked runs fn while holding mu and releases mu before returning.
// The callback runs in the calling goroutine, so deferred work inside fn
// completes before the lock is released.
func DoLocked(mu sync.Locker, fn func()) {
	mu.Lock()
	defer mu.Unlock()
	fn()
}

// DoRLocked runs fn while holding the read lock of mu and releases it before returning.
func DoRLocked(mu *sync.RWMutex, fn func()) {
	mu.RLock()
	defer mu.RUnlock()
	fn()
}

// WithLocked runs fn while holding mu and returns the value produced by fn.
func WithLocked[T any](mu sync.Locker, fn func() T) T {
	mu.Lock()
	defer mu.Unlock()
	return fn()
}

// WithLocked2 runs fn while holding mu and returns both values produced by fn.
func WithLocked2[A, B any](mu sync.Locker, fn func() (A, B)) (A, B) {
	mu.Lock()
	defer mu.Unlock()
	return fn()
}

// WithRLocked2 runs fn while holding the read lock of mu and returns both values produced by fn.
func WithRLocked2[A, B any](mu *sync.RWMutex, fn func() (A, B)) (A, B) {
	mu.RLock()
	defer mu.RUnlock()
	return fn()
}

// WithRLocked runs fn while holding the read lock of mu and returns the value produced by fn.
func WithRLocked[T any](mu *sync.RWMutex, fn func() T) T {
	mu.RLock()
	defer mu.RUnlock()
	return fn()
}
