package query

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// Same-package boundary checks for collectOperatorActuals fail-closed paths
// (CRIT-1797602970021948000-1c57a954 / BLI-1797602970021948000-639af4f5).

func TestCollectOperatorActuals_NilOrEmptyPlanProducesNoFabricatedOperators(t *testing.T) {
	t.Parallel()

	require.Nil(t, collectOperatorActuals(nil))
	require.Nil(t, collectOperatorActuals(&traversal.PhysicalPlan{}))
	require.Nil(t, collectOperatorActuals(&traversal.PhysicalPlan{Root: nil}))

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

func TestCollectOperatorActuals_StructureOnlyNeverSetsRowsOrElapsed(t *testing.T) {
	t.Parallel()

	plan := &traversal.PhysicalPlan{
		Root: &traversal.PhysicalOperator{
			Type: traversal.OpKindScan,
			Children: []*traversal.PhysicalOperator{
				{Type: traversal.OpFilter},
			},
		},
	}
	ops := collectOperatorActuals(plan)
	require.Len(t, ops, 2)
	for _, op := range ops {
		require.Nil(t, op.Rows, "must not fabricate operator rows")
		require.Nil(t, op.ElapsedMs, "must not fabricate operator elapsed_ms")
	}
}
