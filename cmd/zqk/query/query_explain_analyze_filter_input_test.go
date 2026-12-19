package query

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// Residual Filter actuals must project measured input rows
// (BLI-1797625633875967500-91ef0ade / PRI-1797625646712658000-b4dbc160).

func TestCollectOperatorActuals_FilterProjectsMeasuredInputRows(t *testing.T) {
	t.Parallel()
	plan := &traversal.PhysicalPlan{
		Root: &traversal.PhysicalOperator{
			Type:     traversal.OpFilter,
			Children: []*traversal.PhysicalOperator{{Type: traversal.OpKindScan}},
		},
		FilterInput:      8,
		FilterOutput:     3,
		FilterElapsedMs:  0.4,
		FilterMetricsSet: true,
		SeedInspections:  10,
		SeedMetricsSet:   true,
	}
	ops := collectOperatorActuals(plan, 2, 1.25)
	require.Equal(t, "Filter", ops[0].OpType)
	require.NotNil(t, ops[0].Rows)
	require.Equal(t, 3, *ops[0].Rows)
	require.NotNil(t, ops[0].RowsIn)
	require.Equal(t, 8, *ops[0].RowsIn)
}

func TestExecuteIndexedQuery_FilterActualsIncludeMeasuredInputRows(t *testing.T) {
	idx := traversal.NewGraphIndex()
	idx.AddNode("BLI-FI1", "backlog_item", map[string]any{"id": "BLI-FI1", "status": "active"})
	idx.AddNode("BLI-FI2", "backlog_item", map[string]any{"id": "BLI-FI2", "status": "done"})
	ast, err := traversal.ParseZPARQL(`MATCH (b:backlog_item) WHERE b.status = "active" RETURN b.id;`)
	require.NoError(t, err)
	res, plan, err := ExecuteIndexedQuery(context.Background(), idx, ast)
	require.NoError(t, err)
	require.True(t, plan.FilterMetricsSet)
	require.GreaterOrEqual(t, plan.FilterInput, plan.FilterOutput)

	ops := collectOperatorActuals(plan, len(res.Rows), 1.0)
	require.Equal(t, "Filter", ops[1].OpType)
	require.NotNil(t, ops[1].RowsIn)
	require.Equal(t, plan.FilterInput, *ops[1].RowsIn)
	require.Equal(t, plan.FilterOutput, *ops[1].Rows)

	raw, err := json.Marshal(ops[1])
	require.NoError(t, err)
	var doc map[string]any
	require.NoError(t, json.Unmarshal(raw, &doc))
	require.Contains(t, doc, "rows_in")
	require.Equal(t, float64(plan.FilterInput), doc["rows_in"])
}
