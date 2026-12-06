package koi

import (
	"math"
	"testing"
)

func TestGetIntAndInt64_RejectNaNInfAndOverflowFloats(t *testing.T) {
	badFloats := []any{
		math.NaN(),
		math.Inf(1),
		math.Inf(-1),
		float64(math.MaxInt64), // rounds to 2^63, overflows int64
		1e30,
		-1e30,
		float32(math.NaN()),
		float32(math.Inf(1)),
		float32(math.Inf(-1)),
		float32(1e30),
	}

	for _, bf := range badFloats {
		m := map[string]any{"n": bf}
		if got := GetIntOr(m, "n", 42); got != 42 {
			t.Errorf("GetIntOr(%v): expected fallback 42, got %d", bf, got)
		}
		if got := GetInt64Or(m, "n", 99); got != 99 {
			t.Errorf("GetInt64Or(%v): expected fallback 99, got %d", bf, got)
		}
	}

	// Valid finite floats still coerce cleanly.
	if got := GetIntOr(map[string]any{"n": float64(7)}, "n", -1); got != 7 {
		t.Fatalf("expected 7, got %d", got)
	}
	if got := GetInt64Or(map[string]any{"n": float32(-12)}, "n", -1); got != -12 {
		t.Fatalf("expected -12, got %d", got)
	}
}
