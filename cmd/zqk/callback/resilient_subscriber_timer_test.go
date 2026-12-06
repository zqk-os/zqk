package callback

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/circuitbreaker"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
)

func TestResilientSubscriber_BackpressureBlock_FastPathTimeoutAndCancel(t *testing.T) {
	t.Parallel()

	gate := make(chan struct{})
	started := make(chan struct{}, 1)
	inner := NewFuncSubscriber("block_timer_probe", func(ctx context.Context, _ *CallbackEntry) error {
		select {
		case started <- struct{}{}:
		default:
		}
		select {
		case <-gate:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	})

	sub := NewResilientSubscriber(inner, ResilientSubscriberConfig{
		MaxConcurrent:      1,
		ExecutionTimeout:   2 * time.Second,
		BlockTimeout:       30 * time.Millisecond,
		BackpressurePolicy: BackpressureBlock,
		Breaker:            circuitbreaker.NewCircuitBreaker(),
	})

	// Occupy the single concurrency slot via fast-path acquisition.
	holderDone := make(chan error, 1)
	goroutinelabels.NewGoroutine("test_resilient_holder", "hold single concurrency slot").StartSimple(func() {
		holderDone <- sub.Notify(context.Background(), &CallbackEntry{Timestamp: time.Now()})
	})
	<-started

	// 1. Contended caller times out cleanly when slot stays full.
	err := sub.Notify(context.Background(), &CallbackEntry{Timestamp: time.Now()})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "timed out waiting for concurrency slot")

	// 2. Contended caller cancels promptly on ctx.Done() with timer stopped.
	cancelCtx, cancel := context.WithCancel(context.Background())
	cancel()
	err = sub.Notify(cancelCtx, &CallbackEntry{Timestamp: time.Now()})
	require.ErrorIs(t, err, context.Canceled)

	// 3. Release slot and confirm subsequent caller succeeds on fast path.
	close(gate)
	require.NoError(t, <-holderDone)
	require.NoError(t, sub.Notify(context.Background(), &CallbackEntry{Timestamp: time.Now()}))
}
