package validation

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/zqk-os/zqk/pkg/objects"
)

func TestValidateEvidenceGradeConstraints(t *testing.T) {
	// Criterion requiring executed cannot be complete with replayed.
	errs := ValidateEvidenceGradeConstraints(objects.KindCriteria, map[string]any{
		objects.FieldKeyStatus:           objects.ObjectStatusComplete,
		objects.FieldKeyMinEvidenceGrade: string(objects.EvidenceGradeExecuted),
		objects.FieldKeyEvidenceGrade:    string(objects.EvidenceGradeReplayed),
	})
	assert.Len(t, errs, 1)
	assert.Equal(t, ruleCriteriaMinEvidenceGrade, errs[0].Rule)

	// Criterion requiring executed succeeds when evidence_grade is executed.
	errs = ValidateEvidenceGradeConstraints(objects.KindCriteria, map[string]any{
		objects.FieldKeyStatus:           objects.ObjectStatusComplete,
		objects.FieldKeyMinEvidenceGrade: string(objects.EvidenceGradeExecuted),
		objects.FieldKeyEvidenceGrade:    string(objects.EvidenceGradeExecuted),
	})
	assert.Empty(t, errs)

	// Invalid grade is rejected.
	errs = ValidateEvidenceGradeConstraints(objects.KindTestCase, map[string]any{
		objects.FieldKeyEvidenceGrade: "bogus",
	})
	assert.Len(t, errs, 1)
}
