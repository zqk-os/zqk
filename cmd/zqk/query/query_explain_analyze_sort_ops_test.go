package query

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// Core Sort operator wrapping and measured ORDER BY actuals
// (BLI-1797620375825480500-e6c206a5 / CRIT-1797620375825480000-8a41748a).

func planASTForQuery(t *testing.T, nodeID, query string) *traversal.PhysicalPlan {
	t.Helper()
	idx := traversal.NewGraphIndex()
	idx.AddNode(nodeID, "backlog_item", map[string]any{"id": nodeID})
	ast, err := traversal.ParseZPARQL(query)
	require.NoError(t, err)
	plan, err := traversal.NewQueryPlanner(idx).PlanAST(ast)
	require.NoError(t, err)
	return plan
}

func TestPlanAST_WrapsOrderByAsSort(t *testing.T) {
	t.Parallel()
	plan := planASTForQuery(t, "BLI-S1", `MATCH (b:backlog_item) RETURN b.id ORDER BY b.id;`)
	require.Equal(t, traversal.OpSort, plan.Root.Type)
	require.Equal(t, traversal.OpProject, plan.Root.Children[0].Type)
	require.Equal(t, traversal.OpKindScan, traversal.PlanScanRoot(plan).Type)
}

func TestPlanAST_OmitsSortWithoutOrderBy(t *testing.T) {
	t.Parallel()
	plan := planASTForQuery(t, "BLI-S0", `MATCH (b:backlog_item) RETURN b.id;`)
	require.Equal(t, traversal.OpProject, plan.Root.Type)
}

func TestExecuteIndexedQuery_RecordsSortMetricsOnPlan(t *testing.T) {
	idx := traversal.NewGraphIndex()
	idx.AddNode("BLI-S2", "backlog_item", map[string]any{"id": "BLI-S2"})
	idx.AddNode("BLI-S3", "backlog_item", map[string]any{"id": "BLI-S3"})
	ast, err := traversal.ParseZPARQL(`MATCH (b:backlog_item) RETURN b.id ORDER BY b.id;`)
	require.NoError(t, err)
	res, plan, err := ExecuteIndexedQuery(context.Background(), idx, ast)
	require.NoError(t, err)
	require.True(t, plan.SortMetricsSet)
	require.Equal(t, len(res.Rows), plan.SortOutput)
	require.GreaterOrEqual(t, plan.SortElapsedMs, 0.0)

	ops := collectOperatorActuals(plan, len(res.Rows), 1.0)
	require.Equal(t, "Sort", ops[0].OpType)
	require.NotNil(t, ops[0].Rows)
	require.Equal(t, plan.SortOutput, *ops[0].Rows)
	require.NotNil(t, ops[0].ElapsedMs)
	require.Equal(t, plan.SortElapsedMs, *ops[0].ElapsedMs)
}

func TestCollectOperatorActuals_SortUsesMeasuredOutputWhenSet(t *testing.T) {
	t.Parallel()
	plan := &traversal.PhysicalPlan{
		Root: &traversal.PhysicalOperator{
			Type: traversal.OpSort,
			Children: []*traversal.PhysicalOperator{{
				Type:     traversal.OpProject,
				Children: []*traversal.PhysicalOperator{{Type: traversal.OpKindScan}},
			}},
		},
		SortOutput:        2,
		SortElapsedMs:     0.11,
		SortMetricsSet:    true,
		ProjectOutput:     2,
		ProjectElapsedMs:  0.3,
		ProjectMetricsSet: true,
		SeedInspections:   8,
		SeedMetricsSet:    true,
		SeedElapsedMs:     0.04,
		SeedElapsedSet:    true,
	}
	ops := collectOperatorActuals(plan, 2, 1.25)
	require.Equal(t, "Sort", ops[0].OpType)
	require.Equal(t, 2, *ops[0].Rows)
	require.Equal(t, 0.11, *ops[0].ElapsedMs)
	require.Equal(t, "Project", ops[1].OpType)
	require.Equal(t, 0.3, *ops[1].ElapsedMs)
	require.NotEqual(t, *ops[0].ElapsedMs, *ops[1].ElapsedMs)
}
