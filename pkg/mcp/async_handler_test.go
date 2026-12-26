package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
)

type dummyHandler struct {
	started chan struct{}
	release chan struct{}
}

func (d *dummyHandler) Handle(ctx context.Context, method string, params json.RawMessage) (any, error) {
	if d.started != nil {
		select {
		case d.started <- struct{}{}:
		default:
		}
	}
	if d.release != nil {
		select {
		case <-d.release:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return "ok", nil
}

func TestAsyncHandler_LifetimeCounters(t *testing.T) {
	t.Parallel()
	var aNil *AsyncHandler
	actNil, totNil := aNil.GetAsyncHandlerStats()
	if actNil != 0 || totNil != 0 {
		t.Fatalf("expected nil stats (0, 0), got (%d, %d)", actNil, totNil)
	}

	handler := &dummyHandler{
		started: make(chan struct{}, 1),
		release: make(chan struct{}),
	}
	ah := NewAsyncHandler(handler, AsyncHandlerConfig{
		MaxConcurrent: 2,
		Timeout:       1 * time.Second,
	})

	aInit, tInit := ah.GetAsyncHandlerStats()
	if aInit != 0 || tInit != 0 {
		t.Fatalf("expected initial stats (0, 0), got (%d, %d)", aInit, tInit)
	}

	var wg sync.WaitGroup
	goroutinelabels.NewGoroutine("test.async_handler.lifetime", "lifetime counters test execution").
		WithWaitGroup(&wg).
		StartSimple(func() {
			_, _ = ah.Handle(context.Background(), "test.method", nil)
		})

	select {
	case <-handler.started:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for handler to start")
	}

	if ah.GetActiveOperations() != 1 {
		close(handler.release)
		wg.Wait()
		t.Fatalf("expected 1 active operation, got %d", ah.GetActiveOperations())
	}

	close(handler.release)
	wg.Wait()

	actAfter, totAfter := ah.GetAsyncHandlerStats()
	if actAfter != 0 || totAfter != 1 {
		t.Fatalf("expected stats (0, 1), got (%d, %d)", actAfter, totAfter)
	}
}

func TestAsyncHandler_CapacityLimit(t *testing.T) {
	t.Parallel()
	handler := &dummyHandler{
		started: make(chan struct{}, 1),
		release: make(chan struct{}),
	}
	ah := NewAsyncHandler(handler, AsyncHandlerConfig{
		MaxConcurrent: 1,
		Timeout:       1 * time.Second,
	})

	var wg sync.WaitGroup
	goroutinelabels.NewGoroutine("test.async_handler.capacity", "capacity limit test execution").
		WithWaitGroup(&wg).
		StartSimple(func() {
			_, _ = ah.Handle(context.Background(), "slow.method", nil)
		})

	select {
	case <-handler.started:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for first handler call to start")
	}

	// Second concurrent call should hit capacity limit
	_, err := ah.Handle(context.Background(), "fast.method", nil)
	close(handler.release)
	wg.Wait()
	if err == nil {
		t.Fatalf("expected error due to capacity limit")
	}
}

func TestAsyncHandler_DeterministicTimeout(t *testing.T) {
	t.Parallel()

	blockCh := make(chan struct{})
	t.Cleanup(func() {
		close(blockCh)
	})

	ah := NewAsyncHandler(HandlerFunc(func(_ context.Context, _ string, _ json.RawMessage) (any, error) {
		<-blockCh
		return map[string]any{"ok": true}, nil
	}), AsyncHandlerConfig{
		MaxConcurrent: 2,
		Timeout:       40 * time.Millisecond,
	})

	res, err := ah.Handle(context.Background(), "blocked.method", nil)
	if res != nil {
		t.Fatalf("expected nil result on timeout, got %#v", res)
	}
	var rpcErr *JSONRPCError
	if !errors.As(err, &rpcErr) {
		t.Fatalf("expected *JSONRPCError on timeout, got %T: %v", err, err)
	}
	if rpcErr.Code != ServerError {
		t.Errorf("expected JSON-RPC error code %d, got %d", ServerError, rpcErr.Code)
	}
	if !strings.Contains(rpcErr.Message, "Operation timed out") {
		t.Errorf("expected timeout message, got %q", rpcErr.Message)
	}
}
