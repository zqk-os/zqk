package orchestration

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
)

func TestIdleWatchdog_SafetyGuards(t *testing.T) {
	t.Parallel()

	var nilWD *IdleWatchdog
	if err := nilWD.Execute(context.Background(), "a1", func(context.Context) error { return nil }); err == nil {
		t.Fatalf("expected error on nil IdleWatchdog")
	}

	wd := &IdleWatchdog{} // zero-value uses defaultIdleTimeout
	if err := wd.Execute(context.Background(), "a1", nil); err == nil {
		t.Fatalf("expected error on nil task")
	}
	cancelledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := wd.Execute(cancelledCtx, "a1", func(context.Context) error { return nil }); err == nil {
		t.Fatalf("expected error on cancelled ctx")
	}
	if err := wd.Execute(context.Background(), "a1", func(context.Context) error { return nil }); err != nil {
		t.Fatalf("zero-value IdleWatchdog should use default timeout and succeed, got %v", err)
	}
}

func TestWorktreePool_SafetyGuards(t *testing.T) {
	t.Parallel()

	var nilPool *WorktreePool
	if _, err := nilPool.Acquire(context.Background(), "a1", time.Minute); err == nil {
		t.Fatalf("expected error on nil pool Acquire")
	}
	if err := nilPool.Release(context.Background(), "h1"); err == nil {
		t.Fatalf("expected error on nil pool Release")
	}
	if nilPool.ActiveCount() != 0 {
		t.Fatalf("expected 0 active count on nil pool")
	}
	if err := nilPool.Close(); err != nil {
		t.Fatalf("expected nil Close on nil pool, got %v", err)
	}

	emptyBasePool := NewWorktreePool("   ", 2)
	if _, err := emptyBasePool.Acquire(context.Background(), "a1", time.Minute); err == nil {
		t.Fatalf("expected error on empty baseDir")
	}

	pool := NewWorktreePool(t.TempDir(), 2)
	defer func() { _ = pool.Close() }()

	cancelledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := pool.Acquire(cancelledCtx, "a1", time.Minute); err == nil {
		t.Fatalf("expected error on cancelled ctx Acquire")
	}

	h, err := pool.Acquire(context.Background(), "a1", time.Minute)
	if err != nil {
		t.Fatalf("Acquire failed: %v", err)
	}
	if h.LeaseExpiry.Location() != time.UTC {
		t.Fatalf("expected UTC LeaseExpiry, got %v", h.LeaseExpiry.Location())
	}
}

func TestSession_SafetyAndConcurrency(t *testing.T) {
	t.Parallel()

	var nilSession *Session
	if err := nilSession.AddAgent(context.Background(), "a1"); err == nil {
		t.Fatalf("expected error on nil session AddAgent")
	}
	if err := nilSession.Start(context.Background(), "t", nil); err == nil {
		t.Fatalf("expected error on nil session Start")
	}
	if nilSession.Status() != "" {
		t.Fatalf("expected empty status on nil session")
	}

	sess := NewSession(nil, nil)
	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		goroutinelabels.NewGoroutine("session-safety-test", "concurrent agent add/status").StartSimple(func() {
			defer wg.Done()
			_ = sess.AddAgent(context.Background(), "agent-1")
			_ = sess.Status()
		})
	}
	wg.Wait()

	if err := sess.Start(context.Background(), "topic-1", nil); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	if sess.Status() == "" {
		t.Fatalf("expected non-empty status after Start")
	}
}
