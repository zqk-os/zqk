package mutation

import (
	"context"
	"math"
	"testing"
)

func TestPreflight_NaNInfRejectionNilGuardsAndDeterministicOrder(t *testing.T) {
	// NaN and ±Inf must not be accepted as valid finite numeric values.
	for _, bad := range []any{math.NaN(), math.Inf(1), math.Inf(-1), float32(math.NaN()), float32(math.Inf(1))} {
		if _, ok := parseNumericValue(bad); ok {
			t.Fatalf("expected parseNumericValue(%v) to return ok=false", bad)
		}
	}
	if got, ok := parseNumericValue(float64(42.5)); !ok || got != 42.5 {
		t.Fatalf("parseNumericValue(42.5) = (%v, %v), want (42.5, true)", got, ok)
	}

	// Nil receiver guards
	var nilVal *DefaultPreflightValidator
	if nilVal.WithStatusResolver(nil) != nil || nilVal.WithSpecLoader(nil) != nil || nilVal.WithLifecycleLoader(nil) != nil {
		t.Fatal("expected nil returns from nil DefaultPreflightValidator setters")
	}
	if _, err := nilVal.Validate(context.Background(), &Mutation{}); err == nil {
		t.Fatal("expected error for nil DefaultPreflightValidator.Validate")
	}

	// Deterministic system-managed field violation ordering + nil ctx safety
	v := NewDefaultPreflightValidator()
	receipt, err := v.Validate(nilContext, &Mutation{
		Action:     ActionCreateNode,
		TargetKind: "goal",
		TargetID:   "GOAL-1001",
		Fields: map[string]any{
			"updated_by": "eve",
			"created_at": "now",
			"hash":       "deadbeef",
		},
	})
	if err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if receipt.Valid || len(receipt.Violations) < 3 {
		t.Fatalf("expected >=3 system field violations, got valid=%v len=%d", receipt.Valid, len(receipt.Violations))
	}
	wantPaths := []string{"fields.created_at", "fields.hash", "fields.updated_by"}
	for i, want := range wantPaths {
		if receipt.Violations[i].FieldPath != want {
			t.Fatalf("violation[%d].FieldPath = %q, want %q", i, receipt.Violations[i].FieldPath, want)
		}
	}
}
