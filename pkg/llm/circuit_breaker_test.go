package llm

import (
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
)

func TestCircuitBreaker_StateTransitions(t *testing.T) {
	now := time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)
	cb := NewCircuitBreaker("http://127.0.0.1:11434/v1", CircuitBreakerConfig{
		FailureThreshold: 3,
		ResetTimeout:     10 * time.Second,
		HalfOpenMaxProbe: 1,
	})
	cb.SetClock(func() time.Time { return now })

	if cb.State() != CircuitClosed {
		t.Fatalf("initial state = %s, want closed", cb.State())
	}
	if err := cb.Allow(); err != nil {
		t.Fatalf("closed breaker should allow: %v", err)
	}

	// 2 failures stay closed.
	cb.RecordFailure()
	cb.RecordFailure()
	if cb.State() != CircuitClosed {
		t.Fatalf("after 2 failures state = %s, want closed", cb.State())
	}

	// 3rd failure opens breaker.
	cb.RecordFailure()
	if cb.State() != CircuitOpen {
		t.Fatalf("after 3 failures state = %s, want open", cb.State())
	}

	// Fail fast while open.
	err := cb.Allow()
	if !errors.Is(err, ErrCircuitOpen) {
		t.Fatalf("open breaker Allow() = %v, want ErrCircuitOpen", err)
	}

	// Advance clock past resetTimeout -> half-open permits 1 probe, rejects 2nd concurrent probe.
	now = now.Add(11 * time.Second)
	if cb.State() != CircuitHalfOpen {
		t.Fatalf("after reset timeout state = %s, want half_open", cb.State())
	}
	if err := cb.Allow(); err != nil {
		t.Fatalf("first half-open probe should be allowed: %v", err)
	}
	if err := cb.Allow(); !errors.Is(err, ErrCircuitOpen) {
		t.Fatalf("second concurrent half-open probe = %v, want ErrCircuitOpen", err)
	}

	// Probe failure immediately re-opens breaker.
	cb.RecordFailure()
	if cb.State() != CircuitOpen {
		t.Fatalf("failed half-open probe should re-open, got %s", cb.State())
	}

	// Advance clock again -> half-open probe succeeds -> transitions back to closed.
	now = now.Add(11 * time.Second)
	if err := cb.Allow(); err != nil {
		t.Fatalf("half-open probe after second cool-down should be allowed: %v", err)
	}
	cb.RecordSuccess()
	if cb.State() != CircuitClosed {
		t.Fatalf("successful half-open probe should close breaker, got %s", cb.State())
	}
	snap := cb.Snapshot()
	if snap.ConsecutiveFailures != 0 || snap.TotalSuccesses != 1 || snap.TotalFailures != 4 {
		t.Fatalf("unexpected snapshot: %+v", snap)
	}
}

func TestCircuitBreakerRegistry_SnapshotsAndConcurrency(t *testing.T) {
	ResetCircuitBreakers()
	t.Cleanup(ResetCircuitBreakers)

	cbB := GetCircuitBreaker("https://api.openai.com/v1")
	cbA := GetCircuitBreaker("https://api.anthropic.com")
	cbA.RecordSuccess()
	cbB.RecordFailure()

	snaps := CircuitBreakerSnapshots()
	if len(snaps) != 2 {
		t.Fatalf("expected 2 snapshots, got %d", len(snaps))
	}
	if snaps[0].Endpoint != "https://api.anthropic.com" || snaps[1].Endpoint != "https://api.openai.com/v1" {
		t.Fatalf("snapshots not sorted by endpoint: %+v", snaps)
	}

	// Concurrent stress test under -race.
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		idx := i
		wg.Add(1)
		goroutinelabels.NewGoroutine("llm_cb_test", "concurrent circuit breaker stress").StartSimple(func() {
			defer wg.Done()
			cb := GetCircuitBreaker("http://127.0.0.1:11434/v1")
			_ = cb.Allow()
			if idx%2 == 0 {
				cb.RecordSuccess()
			} else {
				cb.RecordFailure()
			}
			_ = cb.Snapshot()
		})
	}
	wg.Wait()
}
