package traversal_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// Satisfies REQ-1797590558535192000-9fc1862a / CRIT-1797590559141645000-defb798a:
// ZPARQL AST must compile through QueryPlanner with IndexSeek for id-bound seeds
// and KindScan for kind patterns before result projection.
func TestPlanAST_IndexSeekForIDBoundSeed(t *testing.T) {
	idx := traversal.NewGraphIndex()
	idx.AddNode("BLI-123", "backlog_item", map[string]any{"title": "Seeded"})
	idx.AddNode("CRIT-1", "criteria", map[string]any{"title": "Crit"})
	idx.AddEdge("BLI-123", "criteria_refs", "CRIT-1")

	ast, err := traversal.ParseZPARQL(
		`MATCH (b:backlog_item {id: "BLI-123"})-[:criteria_refs]->(c:criteria) RETURN b.id, c.id;`,
	)
	require.NoError(t, err)

	planner := traversal.NewQueryPlanner(idx)
	plan, err := planner.PlanAST(ast)
	require.NoError(t, err)
	require.NotNil(t, plan)
	require.True(t, plan.IndexSeekUsed, "id-bound seed must select IndexSeek")
	require.Equal(t, traversal.OpProject, plan.Root.Type)
	scan := traversal.PlanScanRoot(plan)
	require.Equal(t, traversal.OpEdgeExpand, scan.Type)
	require.NotEmpty(t, scan.Children)
	require.Equal(t, traversal.OpIndexSeek, scan.Children[0].Type)
}

func TestPlanAST_KindScanForKindPattern(t *testing.T) {
	idx := traversal.NewGraphIndex()
	idx.AddNode("BLI-1", "backlog_item", map[string]any{"status": "planned"})

	ast, err := traversal.ParseZPARQL(`MATCH (b:backlog_item) RETURN b.id;`)
	require.NoError(t, err)

	planner := traversal.NewQueryPlanner(idx)
	plan, err := planner.PlanAST(ast)
	require.NoError(t, err)
	require.NotNil(t, plan)
	require.False(t, plan.IndexSeekUsed)
	require.Equal(t, traversal.OpProject, plan.Root.Type)
	scan := traversal.PlanScanRoot(plan)
	require.Equal(t, traversal.OpKindScan, scan.Type)
	require.Equal(t, "backlog_item", scan.TargetKind)
}

func TestExecute_UsesPlannerPhysicalPlan(t *testing.T) {
	idx := traversal.NewGraphIndex()
	idx.AddNode("BLI-SEEK", "backlog_item", map[string]any{"title": "Seek Me", "status": "planned"})
	for i := 0; i < 50; i++ {
		idx.AddNode(fmt.Sprintf("BLI-NOISE-%03d", i), "backlog_item", map[string]any{"title": "noise"})
	}

	ast, err := traversal.ParseZPARQL(
		`MATCH (b:backlog_item {id: "BLI-SEEK"}) RETURN b.id AS id, b.title AS title;`,
	)
	require.NoError(t, err)

	exec := traversal.NewQueryExecutor(idx)
	res, err := exec.Execute(context.Background(), ast)
	require.NoError(t, err)
	require.Len(t, res.Rows, 1)
	require.Equal(t, "BLI-SEEK", res.Rows[0]["id"])

	plan := exec.LastPlan()
	require.NotNil(t, plan, "Execute must compile a physical plan via QueryPlanner")
	require.True(t, plan.IndexSeekUsed, "id-bound Execute must record IndexSeek")
	require.Equal(t, traversal.OpProject, plan.Root.Type)
	require.Equal(t, traversal.OpIndexSeek, traversal.PlanScanRoot(plan).Type)
}

func TestExecute_KindScanPlanForKindOnlyQuery(t *testing.T) {
	idx := traversal.NewGraphIndex()
	idx.AddNode("BLI-A", "backlog_item", map[string]any{"title": "A"})
	idx.AddNode("GOAL-A", "goal", map[string]any{"title": "G"})

	ast, err := traversal.ParseZPARQL(`MATCH (b:backlog_item) RETURN b.id AS id;`)
	require.NoError(t, err)

	exec := traversal.NewQueryExecutor(idx)
	res, err := exec.Execute(context.Background(), ast)
	require.NoError(t, err)
	require.Len(t, res.Rows, 1)
	require.Equal(t, "BLI-A", res.Rows[0]["id"])

	plan := exec.LastPlan()
	require.NotNil(t, plan)
	require.False(t, plan.IndexSeekUsed)
	require.Equal(t, traversal.OpProject, plan.Root.Type)
	scan := traversal.PlanScanRoot(plan)
	require.Equal(t, traversal.OpKindScan, scan.Type)
	require.Equal(t, "backlog_item", scan.TargetKind)
}
