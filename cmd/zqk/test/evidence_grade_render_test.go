package test

import (
	"bytes"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/testrunner"
)

func TestRenderTestRunResult_ShowsEvidenceGrade(t *testing.T) {
	var buf bytes.Buffer
	res := &testrunner.TestRunResult{
		TestCaseID:        "TST-1",
		Status:            "passed",
		PassedCriteria:    1,
		TotalCriteria:     1,
		TestCaseCompleted: true,
		EvidenceGrade:     string(objects.EvidenceGradeExecuted),
		CriteriaResults: []testrunner.CriterionRunResult{
			{
				CriterionID:   "CRIT-1",
				Command:       "go test ./...",
				Passed:        true,
				EvidenceGrade: string(objects.EvidenceGradeExecuted),
			},
		},
	}

	renderTestRunResult(&buf, "TST-1", res, testrunner.RunOptions{})
	out := buf.String()
	assert.Contains(t, out, "[evidence: executed]")
	assert.Contains(t, out, "Test Case: [COMPLETE] | Evidence: executed")
}

func TestDashboardViews_ShowsEvidenceGrade(t *testing.T) {
	s := NewDashboardState()
	s.TestCases["TST-1"] = &TestCaseModel{
		ID:            "TST-1",
		Title:         "Sample test",
		Status:        objects.ObjectStatusComplete,
		EvidenceGrade: string(objects.EvidenceGradeReplayed),
		Criteria: []*CriterionState{
			{
				ID:            "CRIT-1",
				Status:        objects.ObjectStatusComplete,
				EvidenceGrade: string(objects.EvidenceGradeReplayed),
			},
		},
		TotalCriteria:     1,
		CompletedCriteria: 1,
	}

	var buf strings.Builder
	p := newDashboardPrinters()
	s.renderTestCaseEntryLocked(&buf, p, "TST-1")
	out := buf.String()
	assert.Contains(t, out, "[COMPLETE: replayed]")
	assert.Contains(t, out, "CRIT-1 (replayed)")
}
