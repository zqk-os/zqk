package tdval

import "testing"

func TestTDEValidator_RejectsWhitespaceBypass(t *testing.T) {
	t.Parallel()

	v := NewTDEValidator().WithEnforceSeal(true)
	res := v.Validate(&Envelope{
		ID:        "   \t ",
		Kind:      "  \n ",
		ParentID:  "    ",
		SkillSeal: "        ", // 8 spaces must not bypass min-length seal check
	})
	if res.Valid() {
		t.Fatal("expected whitespace-only envelope fields and seal to fail validation")
	}
	if len(res.Errors) != 4 {
		t.Fatalf("expected 4 validation errors (id, kind, parent_id, skill_seal), got %d: %+v", len(res.Errors), res.Errors)
	}
}

func TestTDEValidatorAndResult_NilReceiverSafety(t *testing.T) {
	t.Parallel()

	var nilRes *TDEResult
	if nilRes.Valid() {
		t.Fatal("expected nil TDEResult.Valid() to return false")
	}
	nilRes.AddError("id", "err", 1)
	nilRes.AddWarning("warn")

	var nilVal *TDEValidator
	res := nilVal.Validate(&Envelope{ID: "ENV-1", Kind: "task", ParentID: "P-1"})
	if !res.Valid() {
		t.Fatalf("expected nil TDEValidator.Validate to succeed for valid envelope, got %+v", res.Errors)
	}
	enforced := nilVal.WithEnforceSeal(true)
	if enforced == nil || !enforced.enforceSeal {
		t.Fatal("expected nil TDEValidator.WithEnforceSeal(true) to allocate configured validator")
	}
}
