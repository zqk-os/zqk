package query

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// Fail-closed boundaries for Sort operator actuals
// (BLI-1797620375825481000-8cfd840a / CRIT-1797620375825481000-c2f7f4ad).

func marshalSortOperatorActual(t *testing.T, op OperatorActual) map[string]any {
	t.Helper()
	data, err := json.Marshal(op)
	require.NoError(t, err)
	var raw map[string]any
	require.NoError(t, json.Unmarshal(data, &raw))
	return raw
}

func TestSortOps_MissingMetricsOmitSortActuals(t *testing.T) {
	t.Parallel()
	plan := &traversal.PhysicalPlan{
		Root: &traversal.PhysicalOperator{
			Type: traversal.OpSort,
			Children: []*traversal.PhysicalOperator{{
				Type:     traversal.OpProject,
				Children: []*traversal.PhysicalOperator{{Type: traversal.OpKindScan}},
			}},
		},
		SortMetricsSet:    false,
		ProjectOutput:     2,
		ProjectElapsedMs:  0.3,
		ProjectMetricsSet: true,
	}
	ops := collectOperatorActuals(plan, 2, 1.0)
	require.Equal(t, "Sort", ops[0].OpType)
	require.Nil(t, ops[0].Rows, "Sort without recorded metrics must omit rows")
	require.Nil(t, ops[0].ElapsedMs)
	require.Equal(t, "Project", ops[1].OpType)
	require.NotNil(t, ops[1].Rows, "Project actuals remain when Sort metrics are missing")
}

func TestSortOps_RecordedZeroSerializes(t *testing.T) {
	t.Parallel()
	plan := &traversal.PhysicalPlan{
		Root: &traversal.PhysicalOperator{
			Type:     traversal.OpSort,
			Children: []*traversal.PhysicalOperator{{Type: traversal.OpProject}},
		},
		SortOutput:     0,
		SortElapsedMs:  0,
		SortMetricsSet: true,
	}
	ops := collectOperatorActuals(plan, 0, 1.25)
	require.NotNil(t, ops[0].Rows)
	require.Equal(t, 0, *ops[0].Rows)
	require.NotNil(t, ops[0].ElapsedMs)
	require.Equal(t, 0.0, *ops[0].ElapsedMs)
	raw := marshalSortOperatorActual(t, ops[0])
	_, hasRows := raw["rows"]
	elapsed, hasElapsed := raw["elapsed_ms"]
	require.True(t, hasRows, "recorded zero Sort output must serialize rows:0")
	require.True(t, hasElapsed, "recorded zero sort time must serialize elapsed_ms:0")
	require.Equal(t, 0.0, elapsed)
}

func TestSortOps_QueriesWithoutOrderByDoNotRecordSortMetrics(t *testing.T) {
	idx := traversal.NewGraphIndex()
	idx.AddNode("BLI-S4", "backlog_item", map[string]any{"id": "BLI-S4"})
	ast, err := traversal.ParseZPARQL(`MATCH (b:backlog_item) RETURN b.id;`)
	require.NoError(t, err)
	_, plan, err := ExecuteIndexedQuery(context.Background(), idx, ast)
	require.NoError(t, err)
	require.False(t, plan.SortMetricsSet)
	require.Equal(t, traversal.OpProject, plan.Root.Type)
}

func TestSortOps_FilterAndProjectSurviveUnderSort(t *testing.T) {
	idx := traversal.NewGraphIndex()
	idx.AddNode("BLI-S5", "backlog_item", map[string]any{"id": "BLI-S5", "status": "active"})
	idx.AddNode("BLI-S6", "backlog_item", map[string]any{"id": "BLI-S6", "status": "done"})
	ast, err := traversal.ParseZPARQL(`MATCH (b:backlog_item) WHERE b.status = "active" RETURN b.id ORDER BY b.id;`)
	require.NoError(t, err)
	res, plan, err := ExecuteIndexedQuery(context.Background(), idx, ast)
	require.NoError(t, err)
	require.Equal(t, traversal.OpSort, plan.Root.Type)
	ops := collectOperatorActuals(plan, len(res.Rows), 1.0)
	require.Equal(t, "Sort", ops[0].OpType)
	require.NotNil(t, ops[0].Rows)
	require.Equal(t, "Project", ops[1].OpType)
	require.NotNil(t, ops[1].Rows)
	require.Equal(t, "Filter", ops[2].OpType)
	require.NotNil(t, ops[2].Rows)
	require.Equal(t, plan.FilterOutput, *ops[2].Rows)
}
