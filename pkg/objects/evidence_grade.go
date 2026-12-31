package objects

import (
	"fmt"
	"strings"
)

// EvidenceGrade classifies the strength of completion evidence on a test_case, qa_success, or criterion.
type EvidenceGrade string

const (
	EvidenceGradeExecuted  EvidenceGrade = "executed"
	EvidenceGradeReplayed  EvidenceGrade = "replayed"
	EvidenceGradeSimulated EvidenceGrade = "simulated"
	EvidenceGradeAttested  EvidenceGrade = "attested"
)

var evidenceGradeRank = map[EvidenceGrade]int{
	EvidenceGradeAttested:  1,
	EvidenceGradeSimulated: 2,
	EvidenceGradeReplayed:  3,
	EvidenceGradeExecuted:  4,
}

// ValidEvidenceGrades lists all recognized evidence grades in ascending strength order.
func ValidEvidenceGrades() []EvidenceGrade {
	return []EvidenceGrade{
		EvidenceGradeAttested,
		EvidenceGradeSimulated,
		EvidenceGradeReplayed,
		EvidenceGradeExecuted,
	}
}

// ParseEvidenceGrade normalizes and validates an evidence grade string.
func ParseEvidenceGrade(raw string) (EvidenceGrade, error) {
	norm := EvidenceGrade(strings.ToLower(strings.TrimSpace(raw)))
	if _, ok := evidenceGradeRank[norm]; !ok {
		return "", fmt.Errorf("invalid evidence grade %q (want one of: executed, replayed, simulated, attested)", raw)
	}
	return norm, nil
}

// IsValidEvidenceGrade reports whether raw is a recognized evidence grade.
func IsValidEvidenceGrade(raw string) bool {
	_, err := ParseEvidenceGrade(raw)
	return err == nil
}

// MeetsMinimumEvidenceGrade reports whether actual satisfies the optional minimum grade.
// An empty minimum allows any grade (including empty). When minimum is non-empty, actual must be
// a valid grade at least as strong as minimum (executed > replayed > simulated > attested).
func MeetsMinimumEvidenceGrade(actual, minimum string) (bool, error) {
	minTrim := strings.TrimSpace(minimum)
	if minTrim == "" {
		return true, nil
	}
	minGrade, err := ParseEvidenceGrade(minTrim)
	if err != nil {
		return false, err
	}
	actTrim := strings.TrimSpace(actual)
	if actTrim == "" {
		return false, fmt.Errorf("evidence grade is required (minimum %q)", minGrade)
	}
	actGrade, err := ParseEvidenceGrade(actTrim)
	if err != nil {
		return false, err
	}
	if evidenceGradeRank[actGrade] < evidenceGradeRank[minGrade] {
		return false, fmt.Errorf("evidence grade %q does not meet minimum required grade %q", actGrade, minGrade)
	}
	return true, nil
}
