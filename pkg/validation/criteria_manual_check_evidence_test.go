package validation

import (
	"context"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/objects"
)

func TestValidateCriteriaManualCheckEvidence_TransitionToValidated(t *testing.T) {
	t.Parallel()

	gv := &GoValidator{}
	ctx := context.Background()

	// 1. manual_check with empty evidence -> rejected on transition in_progress -> validated
	critNoEvidence := map[string]any{
		objects.FieldKeyID:               "CRIT-MANUAL-001",
		objects.FieldKeyKind:             objects.KindCriteria,
		objects.FieldKeyStatus:           "validated",
		objects.FieldKeyValidationMethod: "manual_check",
	}
	errs, _ := gv.ValidateLifecycleState(ctx, objects.KindCriteria, "validated", "in_progress", critNoEvidence, nil)
	if len(errs) == 0 {
		t.Fatal("expected validation error when manual_check criteria transitions to validated with empty evidence")
	}
	if errs[0].Field != objects.FieldKeyEvidence || errs[0].Rule != ruleCriteriaManualCheckEvidReq {
		t.Fatalf("unexpected error: %+v", errs[0])
	}

	// 2. manual_check with whitespace-only evidence -> rejected
	critBlankEvidence := map[string]any{
		objects.FieldKeyID:               "CRIT-MANUAL-002",
		objects.FieldKeyKind:             objects.KindCriteria,
		objects.FieldKeyStatus:           "validated",
		objects.FieldKeyValidationMethod: "manual_check",
		objects.FieldKeyEvidence:         "   \t\n  ",
	}
	errs, _ = gv.ValidateLifecycleState(ctx, objects.KindCriteria, "validated", "in_progress", critBlankEvidence, nil)
	if len(errs) == 0 {
		t.Fatal("expected validation error when manual_check criteria transitions to validated with blank evidence")
	}
	if !strings.Contains(errs[0].Message, "manual_check") {
		t.Fatalf("expected error message to mention manual_check, got: %s", errs[0].Message)
	}

	// 3. manual_check with populated evidence -> succeeds
	critWithEvidence := map[string]any{
		objects.FieldKeyID:               "CRIT-MANUAL-003",
		objects.FieldKeyKind:             objects.KindCriteria,
		objects.FieldKeyStatus:           "validated",
		objects.FieldKeyValidationMethod: "manual_check",
		objects.FieldKeyEvidence:         "Verified manually in staging: command output matched expected schema.",
	}
	errs, _ = gv.ValidateLifecycleState(ctx, objects.KindCriteria, "validated", "in_progress", critWithEvidence, nil)
	if len(errs) != 0 {
		t.Fatalf("expected no validation errors when manual_check criteria has evidence, got: %+v", errs)
	}

	// 4. automated_test with empty evidence -> not blocked by manual_check rule
	critAutomated := map[string]any{
		objects.FieldKeyID:               "CRIT-AUTO-001",
		objects.FieldKeyKind:             objects.KindCriteria,
		objects.FieldKeyStatus:           "validated",
		objects.FieldKeyValidationMethod: "automated_test",
	}
	errs, _ = gv.ValidateLifecycleState(ctx, objects.KindCriteria, "validated", "in_progress", critAutomated, nil)
	if len(errs) != 0 {
		t.Fatalf("expected no validation errors for automated_test criteria, got: %+v", errs)
	}

	// 5. manual_check transitioning to in_progress with empty evidence -> allowed
	critInProgress := map[string]any{
		objects.FieldKeyID:               "CRIT-MANUAL-004",
		objects.FieldKeyKind:             objects.KindCriteria,
		objects.FieldKeyStatus:           "in_progress",
		objects.FieldKeyValidationMethod: "manual_check",
	}
	errs, _ = gv.ValidateLifecycleState(ctx, objects.KindCriteria, "in_progress", "awaiting_verification", critInProgress, nil)
	if len(errs) != 0 {
		t.Fatalf("expected no validation errors for transition to in_progress, got: %+v", errs)
	}
}
