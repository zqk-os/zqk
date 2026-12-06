package crud

import (
	"math"
	"testing"
)

func TestCompareEqual_UncomparableDynamicTypesDoNotPanic(t *testing.T) {
	if !CompareEqual([]any{"a", 1}, []any{"a", 1}) {
		t.Fatalf("expected equal []any slices to return true")
	}
	if CompareEqual([]any{"a", 1}, []any{"a", 2}) {
		t.Fatalf("expected unequal []any slices to return false")
	}
	if !CompareEqual(map[string]any{"k": "v"}, map[string]any{"k": "v"}) {
		t.Fatalf("expected equal map[string]any to return true")
	}
	if CompareEqual(map[string]any{"k": "v"}, map[string]any{"k": "other"}) {
		t.Fatalf("expected unequal map[string]any to return false")
	}
	if CompareEqual([]any{"a"}, "a") {
		t.Fatalf("expected slice vs scalar to return false without panic")
	}
}

func TestCompareValues_Float64NaNStrictWeakOrdering(t *testing.T) {
	nan := math.NaN()
	if got := CompareValues(nan, nan); got != 0 {
		t.Fatalf("expected CompareValues(NaN, NaN) == 0, got %d", got)
	}
	if got := CompareValues(nan, 1.0); got != -1 {
		t.Fatalf("expected CompareValues(NaN, 1.0) == -1, got %d", got)
	}
	if got := CompareValues(1.0, nan); got != 1 {
		t.Fatalf("expected CompareValues(1.0, NaN) == 1, got %d", got)
	}
}
