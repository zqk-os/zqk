package query

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// CLI indexed query must expand untyped MATCH hops and return neighbors
// (BLI-1797637816423517500-a7bc8c0d / PRI-1797637846862003000-d5c1eb27).

func untypedPathCLIIndex() *traversal.GraphIndex {
	idx := traversal.NewGraphIndex()
	idx.AddNode("REQ-CLI-U1", "requirement", map[string]any{"id": "REQ-CLI-U1"})
	idx.AddNode("GOAL-CLI-U1", "goal", map[string]any{"id": "GOAL-CLI-U1"})
	idx.AddNode("REQ-CLI-U2", "requirement", map[string]any{"id": "REQ-CLI-U2"})
	idx.AddEdge("REQ-CLI-U1", "goal_refs", "GOAL-CLI-U1")
	return idx
}

func TestExecuteIndexedQuery_UntypedPathMatchReturnsNeighbors(t *testing.T) {
	idx := untypedPathCLIIndex()
	ast, err := traversal.ParseZPARQL(
		`MATCH (r:requirement)-[]->(g:goal) RETURN r.id AS rid, g.id AS gid;`,
	)
	require.NoError(t, err)

	res, plan, err := ExecuteIndexedQuery(context.Background(), idx, ast)
	require.NoError(t, err)
	require.NotNil(t, plan)
	require.Equal(t, traversal.OpEdgeExpand, traversal.PlanScanRoot(plan).Type)
	require.Equal(t, traversal.OpKindScan, traversal.PlanScanRoot(plan).Children[0].Type)
	require.Len(t, res.Rows, 1)
	require.Equal(t, "REQ-CLI-U1", res.Rows[0]["rid"])
	require.Equal(t, "GOAL-CLI-U1", res.Rows[0]["gid"])
}
