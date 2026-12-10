package concurrency

import (
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
)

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
	if err := mgr.WaitWithContext(nil, "hot"); err != nil {
		t.Fatalf("WaitWithContext(nil, hot) returned error: %v", err)
	}
}

func TestHelpers_NilGuards(t *testing.T) {
	if PollUntil(nil, time.Millisecond, nil) {
		t.Fatalf("expected PollUntil with nil condition to return false")
	}
	if !PollUntil(nil, time.Millisecond, func() bool { return true }) {
		t.Fatalf("expected PollUntil with nil ctx and true condition to return true")
	}

	// RunWithMaxWait with nil fn must not panic.
	RunWithMaxWait(nil, 10*time.Millisecond)

	var mu sync.Mutex
	cond := sync.NewCond(&mu)
	if err := WaitCondContext(nil, nil, &mu, func() bool { return true }); err == nil {
		t.Fatalf("expected error for nil cond")
	}
	if err := WaitCondContext(nil, cond, nil, func() bool { return true }); err == nil {
		t.Fatalf("expected error for nil mu")
	}
	if err := WaitCondContext(nil, cond, &mu, nil); err == nil {
		t.Fatalf("expected error for nil ready")
	}
	if err := WaitCondContext(nil, cond, &mu, func() bool { return true }); err != nil {
		t.Fatalf("expected nil error for nil ctx when ready is true, got %v", err)
	}
}
