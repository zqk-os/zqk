package concurrency

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
)

// nilContext is a nil context for calls that intentionally pass or clear a nil context.
var nilContext context.Context

func TestWaitGroupManager_ConcurrentGetGroupAndCleanupNoRace(t *testing.T) {
	mgr := NewWaitGroupManager()
	mgr.CreateGroup("hot", "op")

	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		idx := i
		goroutinelabels.NewGoroutine("test", fmt.Sprintf("wg-get-race-%d", idx)).StartSimple(func() {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				_ = mgr.GetGroup("hot")
				_ = mgr.CreateGroup("hot", "op")
				_ = mgr.CleanupStaleGroups(time.Hour)
			}
		})
	}
	wg.Wait()

	// WaitWithContext with nil ctx should not panic.
	if err := mgr.WaitWithContext(nilContext, "hot"); err != nil {
		t.Fatalf("WaitWithContext(nil, hot) returned error: %v", err)
	}
}

func TestHelpers_NilGuards(t *testing.T) {
	if PollUntil(nilContext, time.Millisecond, nil) {
		t.Fatalf("expected PollUntil with nil condition to return false")
	}
	if !PollUntil(nilContext, time.Millisecond, func() bool { return true }) {
		t.Fatalf("expected PollUntil with nil ctx and true condition to return true")
	}

	// RunWithMaxWait with nil fn must not panic.
	RunWithMaxWait(nil, 10*time.Millisecond)

	var mu sync.Mutex
	cond := sync.NewCond(&mu)
	if err := WaitCondContext(nilContext, nil, &mu, func() bool { return true }); err == nil {
		t.Fatalf("expected error for nil cond")
	}
	if err := WaitCondContext(nilContext, cond, nil, func() bool { return true }); err == nil {
		t.Fatalf("expected error for nil mu")
	}
	if err := WaitCondContext(nilContext, cond, &mu, nil); err == nil {
		t.Fatalf("expected error for nil ready")
	}
	if err := WaitCondContext(nilContext, cond, &mu, func() bool { return true }); err != nil {
		t.Fatalf("expected nil error for nil ctx when ready is true, got %v", err)
	}
}
