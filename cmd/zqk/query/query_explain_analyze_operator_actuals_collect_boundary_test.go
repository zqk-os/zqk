package query

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

func TestCollectOperatorActuals_NilOrEmptyPlanProducesNoFabricatedOperators(t *testing.T) {
	t.Parallel()

	require.Nil(t, collectOperatorActuals(nil, 0, 0))
	require.Nil(t, collectOperatorActuals(&traversal.PhysicalPlan{}, 1, 1))
	require.Nil(t, collectOperatorActuals(&traversal.PhysicalPlan{Root: nil}, 1, 1))

	report := newExplainAnalyzeReport(nil, 7, 1.25)
	require.Nil(t, report.Operators)
	require.Equal(t, 7, report.RowsReturned)
	require.Equal(t, 1.25, report.ElapsedMs)

	data, err := json.Marshal(report)
	require.NoError(t, err)
	var raw map[string]any
	require.NoError(t, json.Unmarshal(data, &raw))
	_, hasOps := raw["operators"]
	require.False(t, hasOps)
	require.EqualValues(t, 7, raw["rows_returned"])
	require.EqualValues(t, 1.25, raw["elapsed_ms"])
}
