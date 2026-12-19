package query

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// Core Limit operator wrapping and measured LIMIT/OFFSET actuals
// (BLI-1797620381154146500-15c08a90 / CRIT-1797620381154146000-ea1b2de8).

func TestPlanAST_WrapsLimitOffsetAsLimit(t *testing.T) {
	t.Parallel()
	plan := planASTForQuery(t, "BLI-L1", `MATCH (b:backlog_item) RETURN b.id LIMIT 1;`)
	require.Equal(t, traversal.OpLimit, plan.Root.Type)
	require.Equal(t, traversal.OpProject, plan.Root.Children[0].Type)
	require.Equal(t, traversal.OpKindScan, traversal.PlanScanRoot(plan).Type)
}

func TestPlanAST_WrapsLimitOffsetTogetherAsLimit(t *testing.T) {
	t.Parallel()
	plan := planASTForQuery(t, "BLI-L1O", `MATCH (b:backlog_item) RETURN b.id LIMIT 1 OFFSET 1;`)
	require.Equal(t, traversal.OpLimit, plan.Root.Type)
	require.Equal(t, traversal.OpProject, plan.Root.Children[0].Type)
}

func TestPlanAST_OmitsLimitWithoutLimitOffset(t *testing.T) {
	t.Parallel()
	plan := planASTForQuery(t, "BLI-L0", `MATCH (b:backlog_item) RETURN b.id;`)
	require.Equal(t, traversal.OpProject, plan.Root.Type)
}

func TestPlanAST_WrapsLimitAboveSortWhenOrderByAndLimit(t *testing.T) {
	t.Parallel()
	plan := planASTForQuery(t, "BLI-L1S", `MATCH (b:backlog_item) RETURN b.id ORDER BY b.id LIMIT 1;`)
	require.Equal(t, traversal.OpLimit, plan.Root.Type)
	require.Equal(t, traversal.OpSort, plan.Root.Children[0].Type)
	require.Equal(t, traversal.OpProject, plan.Root.Children[0].Children[0].Type)
	require.Equal(t, traversal.OpKindScan, traversal.PlanScanRoot(plan).Type)
}

func TestExecuteIndexedQuery_RecordsLimitMetricsOnPlan(t *testing.T) {
	idx := traversal.NewGraphIndex()
	idx.AddNode("BLI-L2", "backlog_item", map[string]any{"id": "BLI-L2"})
	idx.AddNode("BLI-L3", "backlog_item", map[string]any{"id": "BLI-L3"})
	ast, err := traversal.ParseZPARQL(`MATCH (b:backlog_item) RETURN b.id LIMIT 1;`)
	require.NoError(t, err)
	res, plan, err := ExecuteIndexedQuery(context.Background(), idx, ast)
	require.NoError(t, err)
	require.True(t, plan.LimitMetricsSet)
	require.Equal(t, len(res.Rows), plan.LimitOutput)
	require.Equal(t, 1, plan.LimitOutput)
	require.True(t, plan.ProjectMetricsSet)
	require.Equal(t, 2, plan.ProjectOutput, "Project rows stay pre-slice when Limit is present")
	require.GreaterOrEqual(t, plan.LimitElapsedMs, 0.0)

	ops := collectOperatorActuals(plan, len(res.Rows), 1.0)
	require.Equal(t, "Limit", ops[0].OpType)
	require.NotNil(t, ops[0].Rows)
	require.Equal(t, plan.LimitOutput, *ops[0].Rows)
	require.NotNil(t, ops[0].ElapsedMs)
	require.Equal(t, plan.LimitElapsedMs, *ops[0].ElapsedMs)
	require.Equal(t, "Project", ops[1].OpType)
	require.NotNil(t, ops[1].Rows)
	require.Equal(t, plan.ProjectOutput, *ops[1].Rows)
}

func TestCollectOperatorActuals_LimitUsesMeasuredOutputWhenSet(t *testing.T) {
	t.Parallel()
	plan := &traversal.PhysicalPlan{
		Root: &traversal.PhysicalOperator{
			Type: traversal.OpLimit,
			Children: []*traversal.PhysicalOperator{{
				Type:     traversal.OpProject,
				Children: []*traversal.PhysicalOperator{{Type: traversal.OpKindScan}},
			}},
		},
		LimitOutput:       1,
		LimitElapsedMs:    0.05,
		LimitMetricsSet:   true,
		ProjectOutput:     2,
		ProjectElapsedMs:  0.3,
		ProjectMetricsSet: true,
		SeedInspections:   8,
		SeedMetricsSet:    true,
		SeedElapsedMs:     0.04,
		SeedElapsedSet:    true,
	}
	ops := collectOperatorActuals(plan, 1, 1.25)
	require.Equal(t, "Limit", ops[0].OpType)
	require.Equal(t, 1, *ops[0].Rows)
	require.Equal(t, 0.05, *ops[0].ElapsedMs)
	require.Equal(t, "Project", ops[1].OpType)
	require.Equal(t, 2, *ops[1].Rows)
	require.Equal(t, 0.3, *ops[1].ElapsedMs)
	require.NotEqual(t, *ops[0].ElapsedMs, *ops[1].ElapsedMs)
	require.NotEqual(t, *ops[0].Rows, *ops[1].Rows)
}
