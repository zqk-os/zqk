package koi

import (
	"math"
	"testing"
)

func TestGetIntAndInt64Or_RejectsNaNInfAndOverflow(t *testing.T) {
	cases := []struct {
		name string
		val  any
	}{
		{"float64_nan", math.NaN()},
		{"float64_pos_inf", math.Inf(1)},
		{"float64_neg_inf", math.Inf(-1)},
		{"float64_overflow_max", float64(math.MaxInt64)},
		{"float64_overflow_huge", 1e30},
		{"float64_underflow_huge", -1e30},
		{"float32_nan", float32(math.NaN())},
		{"float32_pos_inf", float32(math.Inf(1))},
		{"float32_overflow", float32(1e30)},
	}

	for _, tc := range cases {
		m := map[string]any{"n": tc.val}
		if got := GetIntOr(m, "n", 42); got != 42 {
			t.Errorf("%s: GetIntOr = %d, want fallback 42", tc.name, got)
		}
		if got := GetInt64Or(m, "n", 99); got != 99 {
			t.Errorf("%s: GetInt64Or = %d, want fallback 99", tc.name, got)
		}
	}

	// Valid finite floats within range still coerce normally.
	if got := GetIntOr(map[string]any{"n": float64(17.9)}, "n", 0); got != 17 {
		t.Fatalf("GetIntOr valid float64 = %d, want 17", got)
	}
	if got := GetInt64Or(map[string]any{"n": float32(-25.0)}, "n", 0); got != -25 {
		t.Fatalf("GetInt64Or valid float32 = %d, want -25", got)
	}
}
