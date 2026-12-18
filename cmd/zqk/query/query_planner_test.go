package query

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// CLI path must route ZPARQL through QueryPlanner IndexSeek/KindScan physical plans
// (REQ-1797590558535192000-9fc1862a / CRIT-1797590559141645000-defb798a).
func TestExecuteIndexedQuery_IndexSeekForIDBoundSeed(t *testing.T) {
	idx := traversal.NewGraphIndex()
	idx.AddNode("BLI-CLI-001", "backlog_item", map[string]any{
		"title":  "CLI Planner Seed",
		"status": "planned",
	})
	idx.AddNode("CRIT-CLI-001", "criteria", map[string]any{"title": "Acceptance"})
	idx.AddEdge("BLI-CLI-001", "criteria_refs", "CRIT-CLI-001")

	ast, err := traversal.ParseZPARQL(
		`MATCH (b:backlog_item {id: "BLI-CLI-001"})-[:criteria_refs]->(c:criteria) RETURN b.id AS bli, c.id AS crit;`,
	)
	require.NoError(t, err)

	res, plan, err := ExecuteIndexedQuery(context.Background(), idx, ast)
	require.NoError(t, err)
	require.NotNil(t, plan)
	require.True(t, plan.IndexSeekUsed, "CLI indexed query must select IndexSeek for id-bound seed")
	require.Equal(t, traversal.OpProject, plan.Root.Type)
	require.Equal(t, traversal.OpEdgeExpand, traversal.PlanScanRoot(plan).Type)
	require.Equal(t, traversal.OpIndexSeek, traversal.PlanScanRoot(plan).Children[0].Type)
	require.Len(t, res.Rows, 1)
	require.Equal(t, "BLI-CLI-001", res.Rows[0]["bli"])
	require.Equal(t, "CRIT-CLI-001", res.Rows[0]["crit"])
}

func TestExecuteIndexedQuery_KindScanForKindPattern(t *testing.T) {
	idx := traversal.NewGraphIndex()
	idx.AddNode("BLI-CLI-KIND", "backlog_item", map[string]any{"title": "Kind Scan"})
	idx.AddNode("GOAL-CLI-KIND", "goal", map[string]any{"title": "Other"})

	ast, err := traversal.ParseZPARQL(`MATCH (b:backlog_item) RETURN b.id AS id;`)
	require.NoError(t, err)

	res, plan, err := ExecuteIndexedQuery(context.Background(), idx, ast)
	require.NoError(t, err)
	require.NotNil(t, plan)
	require.False(t, plan.IndexSeekUsed)
	require.Equal(t, traversal.OpProject, plan.Root.Type)
	require.Equal(t, traversal.OpKindScan, traversal.PlanScanRoot(plan).Type)
	require.Equal(t, "backlog_item", traversal.PlanScanRoot(plan).TargetKind)
	require.Len(t, res.Rows, 1)
	require.Equal(t, "BLI-CLI-KIND", res.Rows[0]["id"])
}
