package concurrency

import (
	"context"
	"time"
)

// ContextOrBackground returns ctx, or context.Background when ctx is nil.
func ContextOrBackground(ctx context.Context) context.Context {
	if ctx == nil {
		return context.Background()
	}
	return ctx
}

// WithActiveContext replaces a nil context with context.Background and calls fn
// only when the context has not already been canceled.
func WithActiveContext[T any](ctx context.Context, fn func(context.Context) (T, error)) (T, error) {
	ctx = ContextOrBackground(ctx)
	if err := ctx.Err(); err != nil {
		var zero T
		return zero, err
	}
	return fn(ctx)
}

// SleepContext waits for d or until ctx is canceled.
// It returns ctx.Err when the context is canceled before the delay elapses.
func SleepContext(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
