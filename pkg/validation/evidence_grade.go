package validation

import (
	"strings"

	"github.com/zqk-os/zqk/pkg/objects"
)

const ruleCriteriaMinEvidenceGrade = "criteria_min_evidence_grade"

// ValidateEvidenceGradeConstraints validates evidence_grade and min_evidence_grade fields and
// enforces that completed/validated criteria satisfy any declared min_evidence_grade.
func ValidateEvidenceGradeConstraints(kind string, obj map[string]any) []ValidationError {
	if obj == nil {
		return nil
	}
	var errs []ValidationError

	actualGrade := strings.TrimSpace(objects.GetString(obj, objects.FieldKeyEvidenceGrade))
	if actualGrade != "" {
		if _, err := objects.ParseEvidenceGrade(actualGrade); err != nil {
			errs = append(errs, ValidationError{
				Field:   objects.FieldKeyEvidenceGrade,
				Message: err.Error(),
				Rule:    ruleCriteriaMinEvidenceGrade,
			})
		}
	}

	minGrade := strings.TrimSpace(objects.GetString(obj, objects.FieldKeyMinEvidenceGrade))
	if minGrade != "" {
		if _, err := objects.ParseEvidenceGrade(minGrade); err != nil {
			errs = append(errs, ValidationError{
				Field:   objects.FieldKeyMinEvidenceGrade,
				Message: err.Error(),
				Rule:    ruleCriteriaMinEvidenceGrade,
			})
		}
	}

	if kind == objects.KindCriteria && minGrade != "" {
		status := strings.ToLower(strings.TrimSpace(objects.GetString(obj, objects.FieldKeyStatus)))
		if status == objects.ObjectStatusComplete || status == objects.ObjectStatusCompleted || status == objects.ObjectStatusValidated {
			if ok, err := objects.MeetsMinimumEvidenceGrade(actualGrade, minGrade); !ok && err != nil {
				errs = append(errs, ValidationError{
					Field:   objects.FieldKeyEvidenceGrade,
					Message: err.Error(),
					Rule:    ruleCriteriaMinEvidenceGrade,
				})
			}
		}
	}

	return errs
}
