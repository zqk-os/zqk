package query

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// Core Distinct operator wrapping and measured RETURN DISTINCT actuals
// (BLI-1797620656964243500-a40f96c9 / CRIT-1797620656964243000-8a7ea1b8).

func TestPlanAST_WrapsReturnDistinctAsDistinct(t *testing.T) {
	t.Parallel()
	plan := planASTForQuery(t, "BLI-D1", `MATCH (b:backlog_item) RETURN DISTINCT b.id;`)
	require.Equal(t, traversal.OpDistinct, plan.Root.Type)
	require.Equal(t, traversal.OpProject, plan.Root.Children[0].Type)
	require.Equal(t, traversal.OpKindScan, traversal.PlanScanRoot(plan).Type)
}

func TestPlanAST_OmitsDistinctWithoutDistinct(t *testing.T) {
	t.Parallel()
	plan := planASTForQuery(t, "BLI-D0", `MATCH (b:backlog_item) RETURN b.id;`)
	require.Equal(t, traversal.OpProject, plan.Root.Type)
}

func TestPlanAST_WrapsDistinctUnderSortAndLimit(t *testing.T) {
	t.Parallel()
	plan := planASTForQuery(t, "BLI-D1S", `MATCH (b:backlog_item) RETURN DISTINCT b.id ORDER BY b.id LIMIT 1;`)
	require.Equal(t, traversal.OpLimit, plan.Root.Type)
	require.Equal(t, traversal.OpSort, plan.Root.Children[0].Type)
	require.Equal(t, traversal.OpDistinct, plan.Root.Children[0].Children[0].Type)
	require.Equal(t, traversal.OpProject, plan.Root.Children[0].Children[0].Children[0].Type)
	require.Equal(t, traversal.OpKindScan, traversal.PlanScanRoot(plan).Type)
}

func TestExecuteIndexedQuery_RecordsDistinctMetricsOnPlan(t *testing.T) {
	idx := traversal.NewGraphIndex()
	idx.AddNode("BLI-D2", "backlog_item", map[string]any{"id": "BLI-D2", "status": "active"})
	idx.AddNode("BLI-D3", "backlog_item", map[string]any{"id": "BLI-D3", "status": "active"})
	ast, err := traversal.ParseZPARQL(`MATCH (b:backlog_item) RETURN DISTINCT b.status;`)
	require.NoError(t, err)
	res, plan, err := ExecuteIndexedQuery(context.Background(), idx, ast)
	require.NoError(t, err)
	require.True(t, plan.DistinctMetricsSet)
	require.Equal(t, len(res.Rows), plan.DistinctOutput)
	require.Equal(t, 1, plan.DistinctOutput)
	require.True(t, plan.ProjectMetricsSet)
	require.Equal(t, 2, plan.ProjectOutput, "Project rows stay pre-DISTINCT")
	require.GreaterOrEqual(t, plan.DistinctElapsedMs, 0.0)

	ops := collectOperatorActuals(plan, len(res.Rows), 1.0)
	require.Equal(t, "Distinct", ops[0].OpType)
	require.NotNil(t, ops[0].Rows)
	require.Equal(t, plan.DistinctOutput, *ops[0].Rows)
	require.NotNil(t, ops[0].ElapsedMs)
	require.Equal(t, plan.DistinctElapsedMs, *ops[0].ElapsedMs)
	require.Equal(t, "Project", ops[1].OpType)
	require.NotNil(t, ops[1].Rows)
	require.Equal(t, plan.ProjectOutput, *ops[1].Rows)
}

func TestCollectOperatorActuals_DistinctUsesMeasuredOutputWhenSet(t *testing.T) {
	t.Parallel()
	plan := &traversal.PhysicalPlan{
		Root: &traversal.PhysicalOperator{
			Type: traversal.OpDistinct,
			Children: []*traversal.PhysicalOperator{{
				Type:     traversal.OpProject,
				Children: []*traversal.PhysicalOperator{{Type: traversal.OpKindScan}},
			}},
		},
		DistinctOutput:     1,
		DistinctElapsedMs:  0.07,
		DistinctMetricsSet: true,
		ProjectOutput:      2,
		ProjectElapsedMs:   0.3,
		ProjectMetricsSet:  true,
		SeedInspections:    8,
		SeedMetricsSet:     true,
		SeedElapsedMs:      0.04,
		SeedElapsedSet:     true,
	}
	ops := collectOperatorActuals(plan, 1, 1.25)
	require.Equal(t, "Distinct", ops[0].OpType)
	require.Equal(t, 1, *ops[0].Rows)
	require.Equal(t, 0.07, *ops[0].ElapsedMs)
	require.Equal(t, "Project", ops[1].OpType)
	require.Equal(t, 2, *ops[1].Rows)
	require.Equal(t, 0.3, *ops[1].ElapsedMs)
	require.NotEqual(t, *ops[0].ElapsedMs, *ops[1].ElapsedMs)
	require.NotEqual(t, *ops[0].Rows, *ops[1].Rows)
}
