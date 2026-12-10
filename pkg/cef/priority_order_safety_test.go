package cef

import (
	"testing"
)

func TestResultOK_NilReceiver(t *testing.T) {
	var r *Result
	if !r.OK() {
		t.Fatalf("expected nil *Result to report OK() == true")
	}
}

func TestEnforceOrder_NilEnforcerAndDeterministicTieBreakSort(t *testing.T) {
	var e *Enforcer
	// Duplicate item IDs with distinct violation codes/details must sort deterministically.
	itemsA := []PlanItem{
		{ID: "BLI-1", Status: StatusActive, Priority: PriorityLow, PriorityTier: TierP0}, // priority_pairing
		{ID: "BLI-1", Status: StatusInProgress, Priority: "", PriorityTier: TierP1},      // missing_priority
		{ID: "BLI-1", Status: StatusActive, Priority: PriorityLow, PriorityTier: TierP3}, // priority_order_inverted
		{ID: "BLI-0", Status: StatusPlanned, Priority: PriorityCritical, PriorityTier: TierP0},
	}
	itemsB := []PlanItem{
		itemsA[2],
		itemsA[0],
		itemsA[3],
		itemsA[1],
	}

	resA, err := e.EnforceOrder(itemsA)
	if err != nil {
		t.Fatalf("EnforceOrder(itemsA) error: %v", err)
	}
	resB, err := e.EnforceOrder(itemsB)
	if err != nil {
		t.Fatalf("EnforceOrder(itemsB) error: %v", err)
	}
	if resA.OK() || resB.OK() {
		t.Fatalf("expected violations, got OK")
	}
	if len(resA.Violations) != 3 || len(resB.Violations) != 3 {
		t.Fatalf("expected 3 violations each, got %d and %d", len(resA.Violations), len(resB.Violations))
	}
	for i := range resA.Violations {
		if resA.Violations[i] != resB.Violations[i] {
			t.Fatalf("violation[%d] mismatch across input permutations: %+v vs %+v", i, resA.Violations[i], resB.Violations[i])
		}
	}
	if resA.Violations[0].Code != CodeMissingPriority ||
		resA.Violations[1].Code != CodePriorityOrderInverted ||
		resA.Violations[2].Code != CodePriorityPairing {
		t.Fatalf("unexpected tie-break order: %+v", resA.Violations)
	}
}
