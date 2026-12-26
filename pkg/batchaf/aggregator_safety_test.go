package batchaf

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
)

// nilContext is a nil context for calls that intentionally pass or clear a nil context.
var nilContext context.Context

func TestBatchAggregator_NilContextAddAndBackoffOverflow(t *testing.T) {
	opts := DefaultOptions[int]()
	opts.MaxBatchSize = 2
	opts.FlushInterval = 20 * time.Millisecond
	opts.FlushCallback = func(ctx context.Context, batch []int) error {
		return nil
	}

	ba, err := NewBatchAggregator(opts)
	require.NoError(t, err)
	defer func() { _ = ba.Close() }()

	// Nil ctx must not panic on ctx.Done().
	require.NoError(t, ba.Add(nilContext, 1))
	require.NoError(t, ba.Flush())

	// Shift overflow guard for huge attempt counts.
	assert.Equal(t, opts.BackoffBase*32, ba.calculateBackoff(100))
	assert.Equal(t, opts.BackoffBase, ba.calculateBackoff(-1))
}

func TestWorkerPool_ConcurrentDispatchAndStopNoPanic(t *testing.T) {
	wp := NewWorkerPool[int](2, func(b *Batch[int]) {})
	dispatched := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(2)
	goroutinelabels.NewGoroutine("batchaf_test", "dispatcher").StartSimple(func() {
		defer wg.Done()
		for i := 0; i < 100; i++ {
			wp.Dispatch(&Batch[int]{ID: "b"})
			if i == 10 {
				close(dispatched)
			}
		}
	})
	goroutinelabels.NewGoroutine("batchaf_test", "stopper").StartSimple(func() {
		defer wg.Done()
		<-dispatched
		wp.Stop()
	})
	wg.Wait()
	assert.False(t, wp.Dispatch(&Batch[int]{ID: "after-stop"}))
}

func TestBatchAF_NilGuardsAndNonPositiveInterval(t *testing.T) {
	var nilOpts *Options[int]
	assert.Error(t, nilOpts.Validate())

	ts := NewTimerSentinel(0)
	ts.Stop()

	var nilTS *TimerSentinel
	assert.NotPanics(t, func() { nilTS.Stop() })

	rq := NewReclamationQueue[int]()
	assert.NotPanics(t, func() { rq.RegisterInFlight(nil) })

	var nilBA *BatchAggregator[int]
	assert.ErrorIs(t, nilBA.Add(context.Background(), 1), ErrAggregatorClosed)
	assert.ErrorIs(t, nilBA.Flush(), ErrAggregatorClosed)
}
