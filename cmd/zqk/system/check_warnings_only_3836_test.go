package system

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSystemCheck_Issue3836_WarningIDsInSummaryAndWarningsOnlyFilter(t *testing.T) {
	results := []CheckResult{
		{
			ObjectID: "BLI-WARN-1",
			Status:   "warning",
			Issues: []Issue{
				{Tier: 2, Message: "missing optional hint"},
			},
		},
		{
			ObjectID: "BLI-ERR-1",
			Status:   "error",
			Issues: []Issue{
				{Tier: 1, Message: "missing required field"},
			},
		},
	}

	filtered := filterWarningsOnlyResults(results)
	require.Len(t, filtered, 1)
	assert.Equal(t, "BLI-WARN-1", filtered[0].ObjectID)
	require.Len(t, filtered[0].Issues, 1)
	assert.Equal(t, 2, filtered[0].Issues[0].Tier)

	err := EvaluateSystemCheckPristine(filtered, nil, "")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "1 non-blocking warning(s) found")
	assert.Contains(t, err.Error(), "BLI-WARN-1")
}
