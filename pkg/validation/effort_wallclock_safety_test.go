package validation

import (
	"math"
	"strings"
	"testing"
)

func TestParseEffortHoursRecursionAndOverflowSafety(t *testing.T) {
	// Normal range still uses upper bound.
	if h, ok := ParseEffortHours("2-3 days"); !ok || h != 72 {
		t.Fatalf("expected 72h for '2-3 days', got %v, ok=%v", h, ok)
	}

	// Pathological chained dashes must not stack overflow.
	chained := strings.Repeat("1-", 10000) + "2h"
	if h, ok := ParseEffortHours(chained); ok || h != 0 {
		t.Fatalf("expected chained dashes to fail closed, got %v, ok=%v", h, ok)
	}

	// Overflowing multiplication (1e307 * 168 -> +Inf) must fail closed.
	overflowWeeks := "1" + strings.Repeat("0", 307) + "w"
	if h, ok := ParseEffortHours(overflowWeeks); ok || h != 0 {
		t.Fatalf("expected float overflow to fail closed, got %v, ok=%v", h, ok)
	}
}

func TestFormatEffortHoursNaNAndInfSafety(t *testing.T) {
	for _, v := range []float64{math.NaN(), math.Inf(1), math.Inf(-1), -5} {
		if got := FormatEffortHours(v); got != "0h" {
			t.Fatalf("FormatEffortHours(%v) = %q, want %q", v, got, "0h")
		}
		if got := formatEffortHoursFloor(v); got != "0h" {
			t.Fatalf("formatEffortHoursFloor(%v) = %q, want %q", v, got, "0h")
		}
	}
}
