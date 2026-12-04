package validation

import (
	"fmt"
	"strings"

	"github.com/zqk-os/zqk/pkg/objects"
)

const (
	criteriaStatusValidated        = "validated"
	criteriaMethodManualCheck      = "manual_check"
	ruleCriteriaManualCheckEvidReq = "criteria_manual_check_evidence_required"
)

// ValidateCriteriaManualCheckEvidence enforces that a criteria object with
// validation_method == "manual_check" cannot transition to (or be created in)
// status == "validated" without non-empty evidence.
func ValidateCriteriaManualCheckEvidence(kind, status, currentState string, obj map[string]any) *ValidationError {
	if kind != objects.KindCriteria {
		return nil
	}
	if !strings.EqualFold(strings.TrimSpace(status), criteriaStatusValidated) {
		return nil
	}
	// Only enforce when transitioning into validated (or creating directly as validated).
	if currentState != emptyValue && strings.EqualFold(strings.TrimSpace(currentState), criteriaStatusValidated) {
		return nil
	}
	method := strings.TrimSpace(objects.GetString(obj, objects.FieldKeyValidationMethod))
	if !strings.EqualFold(method, criteriaMethodManualCheck) {
		return nil
	}
	if hasNonEmptyCriteriaEvidence(obj) {
		return nil
	}
	return &ValidationError{
		Field:   objects.FieldKeyEvidence,
		Message: "criteria with validation_method 'manual_check' requires non-empty evidence before transitioning to 'validated'",
		Rule:    ruleCriteriaManualCheckEvidReq,
	}
}

func hasNonEmptyCriteriaEvidence(obj map[string]any) bool {
	if obj == nil {
		return false
	}
	raw, ok := obj[objects.FieldKeyEvidence]
	if !ok || raw == nil {
		return false
	}
	switch v := raw.(type) {
	case string:
		return strings.TrimSpace(v) != emptyValue
	case map[string]any:
		return len(v) > 0
	case []any:
		return len(v) > 0
	case []string:
		return len(v) > 0
	default:
		return strings.TrimSpace(fmt.Sprint(v)) != emptyValue
	}
}
