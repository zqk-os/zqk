package hostload

import "testing"

func TestOSSampler_LiveSensorPathBoundary(t *testing.T) {
	t.Parallel()

	s := newOSSampler()
	s.allowInTest = true

	first := s.Snapshot()
	if first.NCPU < 1 {
		t.Fatalf("expected NCPU >= 1, got %d", first.NCPU)
	}
	if first.SampledAt.IsZero() {
		t.Fatal("expected non-zero SampledAt")
	}
	// First live sample has no prior tick baseline, so IdleFraction is unavailable (-1).
	if first.IdleFraction != -1 {
		t.Fatalf("expected first live IdleFraction=-1, got %v", first.IdleFraction)
	}

	second := s.Snapshot()
	if second.NCPU < 1 || second.SampledAt.IsZero() {
		t.Fatalf("unexpected second live snapshot: %+v", second)
	}
}
