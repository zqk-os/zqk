package validation

import (
	"testing"

	"github.com/zqk-os/zqk/pkg/objects"
)

func TestRequirementCompletionVerified_BlocksUnverifiedCriteriaAndTestCase(t *testing.T) {
	t.Parallel()
	gv := NewGoValidator()

	req := map[string]any{
		objects.FieldKeyID:           "REQ-2996-001",
		objects.FieldKeyKind:         objects.KindRequirement,
		objects.FieldKeyStatus:       objects.ObjectStatusComplete,
		objects.FieldKeyCriteriaRefs: []any{"CRIT-2996-001"},
	}

	statuses := map[string]string{
		"CRIT-2996-001": objects.ObjectStatusOriginated,
		"TST-2996-001":  objects.ObjectStatusOriginated,
	}
	deps := map[string][]string{
		"REQ-2996-001":  {"TST-2996-001"},
		"CRIT-2996-001": {"TST-2996-001"},
	}
	opts := &ValidationOptions{
		ObjectStatusLookup: func(id string) (string, error) {
			return statuses[id], nil
		},
		DependentsLookup: func(id string) []string {
			return deps[id]
		},
	}

	if gv.checkRequirementCompletionVerified(req, opts) {
		t.Fatal("expected requirement completion to fail when criteria and test_case are originated")
	}

	// Validating criteria alone while test_case is still originated must still fail closed.
	statuses["CRIT-2996-001"] = objects.ObjectStatusValidated
	if gv.checkRequirementCompletionVerified(req, opts) {
		t.Fatal("expected requirement completion to fail when linked test_case is still originated")
	}

	// Completing test_case while criteria is unverified must also fail closed.
	statuses["CRIT-2996-001"] = objects.ObjectStatusOriginated
	statuses["TST-2996-001"] = objects.ObjectStatusComplete
	if gv.checkRequirementCompletionVerified(req, opts) {
		t.Fatal("expected requirement completion to fail when linked criteria is still originated")
	}

	// Both criteria validated and test_case complete -> passes.
	statuses["CRIT-2996-001"] = objects.ObjectStatusValidated
	statuses["TST-2996-001"] = objects.ObjectStatusComplete
	if !gv.checkRequirementCompletionVerified(req, opts) {
		t.Fatal("expected requirement completion to pass when criteria is validated and test_case is complete")
	}

	// Test case in "passing" status also satisfies the verification gate.
	statuses["TST-2996-001"] = "passing"
	if !gv.checkRequirementCompletionVerified(req, opts) {
		t.Fatal("expected requirement completion to pass when criteria is validated and test_case is passing")
	}
}

func TestRequirementCompletionVerified_NoLinkedTestCaseFailsClosedUnlessMilestoneComplete(t *testing.T) {
	t.Parallel()
	gv := NewGoValidator()

	req := map[string]any{
		objects.FieldKeyID:            "REQ-2996-002",
		objects.FieldKeyKind:          objects.KindRequirement,
		objects.FieldKeyStatus:        objects.ObjectStatusComplete,
		objects.FieldKeyCriteriaRefs:  []any{"CRIT-2996-002"},
		objects.FieldKeyMilestoneRefs: []any{"MIL-2996-001"},
	}
	statuses := map[string]string{
		"CRIT-2996-002": objects.ObjectStatusValidated,
		"MIL-2996-001":  objects.ObjectStatusInProgress,
	}
	opts := &ValidationOptions{
		ObjectStatusLookup: func(id string) (string, error) {
			return statuses[id], nil
		},
		DependentsLookup: func(string) []string {
			return nil
		},
	}

	if gv.checkRequirementCompletionVerified(req, opts) {
		t.Fatal("expected requirement with no linked test_case and incomplete milestone to fail closed")
	}

	// Linked milestone complete satisfies the OR branch.
	statuses["MIL-2996-001"] = objects.ObjectStatusComplete
	if !gv.checkRequirementCompletionVerified(req, opts) {
		t.Fatal("expected requirement with complete linked milestone to pass")
	}
}

func TestRequirementCompletionVerified_ViaPreconditionPipeline(t *testing.T) {
	t.Parallel()
	gv := NewGoValidator()

	req := map[string]any{
		objects.FieldKeyID:           "REQ-2996-003",
		objects.FieldKeyKind:         objects.KindRequirement,
		objects.FieldKeyStatus:       objects.ObjectStatusComplete,
		objects.FieldKeyCriteriaRefs: []any{"CRIT-2996-003"},
	}
	statuses := map[string]string{
		"CRIT-2996-003": objects.ObjectStatusOriginated,
		"TST-2996-003":  objects.ObjectStatusActive,
	}
	opts := &ValidationOptions{
		ObjectStatusLookup: func(id string) (string, error) {
			return statuses[id], nil
		},
		DependentsLookup: func(id string) []string {
			if id == "REQ-2996-003" {
				return []string{"TST-2996-003"}
			}
			return nil
		},
	}

	var recognized bool
	_, met := gv.runLifecyclePreconditionPipeline(PrecondRequirementCompletionVerified, req, opts, &recognized)
	if !recognized {
		t.Fatal("expected PrecondRequirementCompletionVerified to be recognized by pipeline")
	}
	if met {
		t.Fatal("expected pipeline to reject unverified requirement completion")
	}

	statuses["CRIT-2996-003"] = objects.ObjectStatusComplete
	statuses["TST-2996-003"] = objects.ObjectStatusComplete
	_, met = gv.runLifecyclePreconditionPipeline(PrecondRequirementCompletionVerified, req, opts, &recognized)
	if !recognized || !met {
		t.Fatalf("expected pipeline to pass once criteria and test_case are complete (recognized=%v, met=%v)", recognized, met)
	}
}
