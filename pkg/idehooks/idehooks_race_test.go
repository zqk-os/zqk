package idehooks

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
)

func TestManager_NilGuardsAndConcurrentRegisterDispatchRace(t *testing.T) {
	var nilMgr *Manager
	nilMgr.Register(PreToolUse, InterceptorFunc(func(ctx context.Context, event Event) error { return nil }))
	if err := nilMgr.Dispatch(context.Background(), Event{Type: PreToolUse}); err != nil {
		t.Fatalf("nil manager Dispatch returned error: %v", err)
	}

	m := NewManager()
	// Registering nil interceptor must be ignored instead of panicking on Dispatch.
	m.Register(PreToolUse, nil)
	if err := m.Dispatch(context.Background(), Event{Type: PreToolUse}); err != nil {
		t.Fatalf("Dispatch after nil interceptor registration returned error: %v", err)
	}

	var calls atomic.Int64
	const workers = 8
	const iters = 32
	var wg sync.WaitGroup
	wg.Add(workers * 2)
	for i := 0; i < workers; i++ {
		goroutinelabels.NewGoroutine("idehooks_race_register", "register interceptors concurrently in test").StartSimple(func() {
			defer wg.Done()
			for j := 0; j < iters; j++ {
				m.Register(PreToolUse, InterceptorFunc(func(ctx context.Context, event Event) error {
					calls.Add(1)
					return nil
				}))
			}
		})
		goroutinelabels.NewGoroutine("idehooks_race_dispatch", "dispatch events concurrently in test").StartSimple(func() {
			defer wg.Done()
			for j := 0; j < iters; j++ {
				if err := m.Dispatch(context.Background(), Event{Type: PreToolUse}); err != nil {
					t.Errorf("concurrent Dispatch failed: %v", err)
				}
			}
		})
	}
	wg.Wait()

	// Canceled context must abort dispatch before running interceptors.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := m.Dispatch(ctx, Event{Type: PreToolUse}); err == nil {
		t.Fatal("expected canceled context error from Dispatch, got nil")
	}
}
