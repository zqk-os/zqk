package hostload

import (
	"testing"
	"time"
)

func TestOSSampler_GuardsIdleTickUnderflowAndClampsToUnitInterval(t *testing.T) {
	t.Parallel()

	s := newOSSampler()
	now := time.Now()

	// Seed baseline ticks.
	seed := s.snapshotFromSample(now, 8, 0.5, true, 500, 1000, true)
	if seed.IdleFraction != -1.0 {
		t.Fatalf("expected initial seed IdleFraction=-1.0, got %v", seed.IdleFraction)
	}

	// Non-monotonic idle regression (idle < prevIdle while total > prevTot) must NOT underflow uint64.
	snap := s.snapshotFromSample(now.Add(time.Second), 8, 0.5, true, 400, 1200, true)
	if snap.IdleFraction != -1.0 {
		t.Fatalf("expected IdleFraction=-1.0 on idle underflow, got %v", snap.IdleFraction)
	}

	// Overshoot where dIdle > dTot must clamp cleanly to 1.0 instead of poisoning EMA > 1.0.
	snap2 := s.snapshotFromSample(now.Add(2*time.Second), 8, 0.5, true, 900, 1300, true)
	if snap2.IdleFraction < 0 || snap2.IdleFraction > 1.0 {
		t.Fatalf("expected IdleFraction in [0,1], got %v", snap2.IdleFraction)
	}
}
