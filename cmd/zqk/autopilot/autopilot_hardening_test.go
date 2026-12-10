package autopilot

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestExecuteAutopilot_RejectsWhitespacePlanIDAndToleratesNilContext(t *testing.T) {
	t.Parallel()

	err := ExecuteAutopilot(nil, nil, nil, AutopilotOptions{
		PlanID:       "   \t ",
		Intent:       "   ",
		BudgetTokens: 1000,
	}, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "neither priority plan nor natural language intent provided")

	err = ExecuteAutopilot(nil, nil, nil, AutopilotOptions{
		PlanID:       " PRI-100 ",
		BudgetTokens: 1000,
	}, nil)
	require.NoError(t, err)
}
