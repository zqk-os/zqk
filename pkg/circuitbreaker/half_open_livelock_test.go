package circuitbreaker

import (
	"strings"
	"testing"
	"time"
)

func TestCircuitBreaker_HalfOpenProbeFailureAfterWindowDecayReopens(t *testing.T) {
	t.Parallel()
	cb := NewCircuitBreaker()
	for i := 0; i < 3; i++ {
		cb.RecordFailure()
	}

	// Simulate circuit staying open longer than the 30s failure-decay window.
	cb.mu.Lock()
	cb.lastFailure = time.Now().Add(-35 * time.Second)
	cb.mu.Unlock()

	// Transition open -> half-open and consume the probe slot.
	if err := cb.AllowRequest(); err != nil {
		t.Fatalf("expected open -> half-open transition, got %v", err)
	}
	if err := cb.AllowRequest(); err != nil {
		t.Fatalf("expected half-open probe to be allowed, got %v", err)
	}
	if err := cb.AllowRequest(); err == nil || !strings.Contains(err.Error(), "circuit_half_open_probing") {
		t.Fatalf("expected circuit_half_open_probing while probe in flight, got %v", err)
	}

	// Probe fails: previously this reset failureCount to 0 -> 1 (< 3) and left
	// the breaker permanently stuck in half-open with halfOpenAllowed=false.
	cb.RecordFailure()

	// Immediately after probe failure, circuit must be open (not stuck in half-open).
	if err := cb.AllowRequest(); err == nil || !strings.Contains(err.Error(), "circuit_open") {
		t.Fatalf("expected circuit_open after failed half-open probe, got %v", err)
	}

	// After cooldown elapses, circuit must be able to probe again and recover.
	cb.mu.Lock()
	cb.lastFailure = time.Now().Add(-6 * time.Second)
	cb.mu.Unlock()

	if err := cb.AllowRequest(); err != nil {
		t.Fatalf("expected recovery transition to half-open after cooldown, got %v", err)
	}
	cb.RecordSuccess()
	if err := cb.AllowRequest(); err != nil {
		t.Fatalf("expected closed circuit after recovery success, got %v", err)
	}
}
