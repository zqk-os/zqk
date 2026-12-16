package system

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
)

const (
	verdictTestIssuedID   = "BLI-ISSUED"
	verdictTestWithheldID = "BLI-WITHHELD"
	verdictTestSkippedID  = "BLI-SKIPPED"
	verdictTestReason     = "AST audit found 2 structural violations"
	verdictTestGateErr    = "QA Auditor has not issued a verified QASuccess for BLI-SKIPPED"
)

func TestFormatOnceVerdicts_ReportsIssuedWithheldAndFallbackReason(t *testing.T) {
	verify := func(id string) error {
		switch id {
		case verdictTestIssuedID:
			return nil
		case verdictTestSkippedID:
			return errors.New(verdictTestGateErr)
		default:
			return errors.New("gate error should be replaced by auditor reason")
		}
	}
	reasons := map[string]string{verdictTestWithheldID: verdictTestReason}
	lastReason := func(id string) (string, bool) {
		r, ok := reasons[id]
		return r, ok
	}

	got := formatOnceVerdicts([]string{verdictTestIssuedID, verdictTestWithheldID, verdictTestSkippedID}, verify, lastReason)

	assert.Equal(t,
		"truth-sentinel: BLI-ISSUED: QASuccess issued\n"+
			"truth-sentinel: BLI-WITHHELD: QASuccess withheld: "+verdictTestReason+"\n"+
			"truth-sentinel: BLI-SKIPPED: QASuccess withheld: "+verdictTestGateErr+"\n",
		got)
}

func TestFormatOnceVerdicts_BlankAuditorReasonFallsBackToGateError(t *testing.T) {
	verify := func(string) error { return errors.New(verdictTestGateErr) }
	lastReason := func(string) (string, bool) { return "   ", true }

	got := formatOnceVerdicts([]string{verdictTestSkippedID}, verify, lastReason)

	assert.Equal(t, "truth-sentinel: BLI-SKIPPED: QASuccess withheld: "+verdictTestGateErr+"\n", got)
}

func TestFormatOnceVerdicts_NoIDsRendersNothing(t *testing.T) {
	assert.Empty(t, formatOnceVerdicts(nil, func(string) error { return nil }, func(string) (string, bool) { return "", false }))
}
