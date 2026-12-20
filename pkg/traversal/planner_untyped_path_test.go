package traversal_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// Untyped and wildcard path MATCH must compile EdgeExpand and return neighbors
// (BLI-1797637816423517500-a7bc8c0d / PRI-1797637846862003000-d5c1eb27).

func untypedPathIndex(t *testing.T) *traversal.GraphIndex {
	t.Helper()
	idx := traversal.NewGraphIndex()
	idx.AddNode("REQ-U1", "requirement", map[string]any{"id": "REQ-U1"})
	idx.AddNode("GOAL-U1", "goal", map[string]any{"id": "GOAL-U1"})
	idx.AddNode("REQ-U2", "requirement", map[string]any{"id": "REQ-U2"})
	idx.AddEdge("REQ-U1", "goal_refs", "GOAL-U1")
	return idx
}

func TestPlanAST_UntypedPathMatchUsesEdgeExpand(t *testing.T) {
	idx := untypedPathIndex(t)
	ast, err := traversal.ParseZPARQL(`MATCH (r:requirement)-[x]->(g:goal) RETURN r.id, g.id;`)
	require.NoError(t, err)
	plan, err := traversal.NewQueryPlanner(idx).PlanAST(ast)
	require.NoError(t, err)
	scan := traversal.PlanScanRoot(plan)
	require.Equal(t, traversal.OpEdgeExpand, scan.Type)
	require.NotEmpty(t, scan.Children)
	require.Equal(t, traversal.OpKindScan, scan.Children[0].Type)
}

func TestExecute_UntypedPathMatchReturnsNeighbors(t *testing.T) {
	idx := untypedPathIndex(t)
	queries := []string{
		`MATCH (r:requirement)-[]->(g:goal) RETURN r.id AS rid, g.id AS gid;`,
		`MATCH (r:requirement)-[x]->(g:goal) RETURN r.id AS rid, g.id AS gid;`,
	}
	for _, query := range queries {
		t.Run(query, func(t *testing.T) {
			ast, err := traversal.ParseZPARQL(query)
			require.NoError(t, err)
			exec := traversal.NewQueryExecutor(idx)
			res, err := exec.Execute(context.Background(), ast)
			require.NoError(t, err)
			require.Len(t, res.Rows, 1)
			require.Equal(t, "REQ-U1", res.Rows[0]["rid"])
			require.Equal(t, "GOAL-U1", res.Rows[0]["gid"])
			scan := traversal.PlanScanRoot(exec.LastPlan())
			require.Equal(t, traversal.OpEdgeExpand, scan.Type)
		})
	}
}
