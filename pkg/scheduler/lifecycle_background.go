package scheduler

import (
	"sync"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
)

// lifecycleBackgroundTracker counts asynchronous lifecycle work so shutdown and
// test teardown can join it before storage is drained or removed.
// A mutex and condition variable keep registration and waiting race-free even
// when new work is registered while a waiter is checking for completion.
type lifecycleBackgroundTracker struct {
	mu     sync.Mutex
	cond   *sync.Cond
	active int
}

func (t *lifecycleBackgroundTracker) ensureCond() {
	if t.cond == nil {
		t.cond = sync.NewCond(&t.mu)
	}
}

func (t *lifecycleBackgroundTracker) begin() {
	t.mu.Lock()
	t.ensureCond()
	t.active++
	t.mu.Unlock()
}

func (t *lifecycleBackgroundTracker) done() {
	t.mu.Lock()
	t.ensureCond()
	t.active--
	if t.active == 0 {
		t.cond.Broadcast()
	}
	t.mu.Unlock()
}

func (t *lifecycleBackgroundTracker) wait() {
	t.mu.Lock()
	t.ensureCond()
	for t.active > 0 {
		t.cond.Wait()
	}
	t.mu.Unlock()
}

// startLifecycleBackground runs fn asynchronously and records it until fn returns.
func (s *Scheduler) startLifecycleBackground(name, purpose string, fn func()) {
	if s == nil {
		return
	}
	s.lifecycleBackground.begin()
	goroutinelabels.NewGoroutine(name, purpose).
		WithCleanup(s.lifecycleBackground.done).
		StartSimple(fn)
}

// waitForLifecycleBackground blocks until lifecycle background work started so far has finished.
func (s *Scheduler) waitForLifecycleBackground() {
	if s == nil {
		return
	}
	s.lifecycleBackground.wait()
}
