package workflow

import (
	"errors"
	"testing"
)

func TestLintRequirementWithCriteria_NilRequirementAndNilCriteriaFailClosed(t *testing.T) {
	validCriteria := []map[string]any{
		{"id": "CRIT-1", "formula_type": "invariant", "statement": "Schema checksum holds."},
		{"id": "CRIT-2", "formula_type": "dynamic", "statement": "Handler executes under load."},
		{"id": "CRIT-3", "formula_type": "adversarial", "statement": "Malformed payload fails closed."},
	}

	res := LintRequirementWithCriteria(nil, validCriteria)
	if res.Passed {
		t.Fatalf("expected nil requirement to fail closed")
	}
	if err := CheckShovelReadyQuality(nil, validCriteria); !errors.Is(err, ErrThreeFoldFormulaUnsatisfied) {
		t.Fatalf("expected ErrThreeFoldFormulaUnsatisfied for nil req, got %v", err)
	}

	req := map[string]any{
		"id":    "REQ-NIL-CRIT-001",
		"kind":  "requirement",
		"title": "Deterministic Validation",
	}
	withNil := []map[string]any{
		{"id": "CRIT-1", "formula_type": "invariant"},
		{"id": "CRIT-2", "formula_type": "dynamic"},
		nil,
	}
	resNil := LintRequirementWithCriteria(req, withNil)
	if resNil.Passed {
		t.Fatalf("expected nil criterion entry to fail closed")
	}
}

func TestCheckShovelReadyQuality_WrapsErrSuperficialContent(t *testing.T) {
	vagueReq := map[string]any{
		"id":          "REQ-VAGUE-001",
		"kind":        "requirement",
		"title":       "Make code better",
		"description": "Concrete schema validation",
	}
	validCriteria := []map[string]any{
		{"id": "CRIT-1", "formula_type": "invariant", "statement": "Schema checksum holds."},
		{"id": "CRIT-2", "formula_type": "dynamic", "statement": "Handler executes under load."},
		{"id": "CRIT-3", "formula_type": "adversarial", "statement": "Malformed payload fails closed."},
	}

	err := CheckShovelReadyQuality(vagueReq, validCriteria)
	if !errors.Is(err, ErrSuperficialContent) {
		t.Fatalf("expected ErrSuperficialContent for vague requirement, got %v", err)
	}

	bothErr := CheckShovelReadyQuality(vagueReq, validCriteria[:2])
	if !errors.Is(bothErr, ErrSuperficialContent) || !errors.Is(bothErr, ErrThreeFoldFormulaUnsatisfied) {
		t.Fatalf("expected both ErrSuperficialContent and ErrThreeFoldFormulaUnsatisfied, got %v", bothErr)
	}
}
