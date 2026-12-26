package lifecycle

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
)

// nilContext is a nil context for calls that intentionally pass or clear a nil context.
var nilContext context.Context

func TestRunListenerAndUpdaterStopIsIdempotentFastAndHandlesNilInputs(t *testing.T) {
	root := t.TempDir()

	// Nil WAL must return a safe no-op stop function instead of panicking.
	nilStop := RunListenerAndUpdater(nilContext, root, nil, nil)
	nilStop()
	nilStop()

	wal, err := NewLifecycleEventWAL(root)
	if err != nil {
		t.Fatalf("NewLifecycleEventWAL: %v", err)
	}
	stop := RunListenerAndUpdater(nilContext, root, wal, nil)

	// Calling stop concurrently and repeatedly must never panic with double-close
	// and must complete promptly (not hang 15s from double WaitGroup.Add).
	start := time.Now()
	var wg sync.WaitGroup
	for range 4 {
		goroutinelabels.NewGoroutine("test_stop_idempotent", "testing concurrent stop idempotency").
			WithWaitGroup(&wg).
			StartSimple(stop)
	}
	wg.Wait()
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("stop() took %v, expected prompt shutdown without 15s WaitGroup hang", elapsed)
	}

	// Calling stop with an explicit canceled context is also clean and idempotent.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	stop2 := RunListenerAndUpdater(ctx, root, wal, nil)
	stop2()
	stop2()
}
