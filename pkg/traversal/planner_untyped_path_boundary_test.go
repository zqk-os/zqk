package traversal_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// Boundary coverage for untyped and wildcard MATCH hops
// (BLI-1797637816423518000-c87d5284 / PRI-1797637846862003000-d5c1eb27).

func untypedPathBoundaryIndex(t *testing.T) *traversal.GraphIndex {
	t.Helper()
	idx := traversal.NewGraphIndex()
	idx.AddNode("REQ-B1", "requirement", map[string]any{"id": "REQ-B1"})
	idx.AddNode("GOAL-B1", "goal", map[string]any{"id": "GOAL-B1"})
	idx.AddNode("CRIT-B1", "criteria", map[string]any{"id": "CRIT-B1"})
	idx.AddNode("REQ-B2", "requirement", map[string]any{"id": "REQ-B2"})
	idx.AddEdge("REQ-B1", "goal_refs", "GOAL-B1")
	idx.AddEdge("REQ-B1", "criteria_refs", "CRIT-B1")
	return idx
}

func executeUntypedBoundary(t *testing.T, idx *traversal.GraphIndex, query string) *traversal.QueryResult {
	t.Helper()
	ast, err := traversal.ParseZPARQL(query)
	require.NoError(t, err)
	res, err := traversal.NewQueryExecutor(idx).Execute(context.Background(), ast)
	require.NoError(t, err)
	return res
}

func TestExecute_UntypedPathBoundaryHops(t *testing.T) {
	idx := untypedPathBoundaryIndex(t)

	t.Run("wildcard depth", func(t *testing.T) {
		res := executeUntypedBoundary(t, idx, `MATCH (r:requirement)-[*1..1]->(g:goal) RETURN r.id AS rid, g.id AS gid;`)
		require.Len(t, res.Rows, 1)
		require.Equal(t, "REQ-B1", res.Rows[0]["rid"])
		require.Equal(t, "GOAL-B1", res.Rows[0]["gid"])
	})

	t.Run("incoming untyped", func(t *testing.T) {
		res := executeUntypedBoundary(t, idx, `MATCH (g:goal)<-[]-(r:requirement) RETURN g.id AS gid, r.id AS rid;`)
		require.Len(t, res.Rows, 1)
		require.Equal(t, "GOAL-B1", res.Rows[0]["gid"])
		require.Equal(t, "REQ-B1", res.Rows[0]["rid"])
	})

	t.Run("typed hop still expands", func(t *testing.T) {
		res := executeUntypedBoundary(t, idx, `MATCH (r:requirement)-[:goal_refs]->(g:goal) RETURN r.id AS rid, g.id AS gid;`)
		require.Len(t, res.Rows, 1)
		require.Equal(t, "GOAL-B1", res.Rows[0]["gid"])
	})

	t.Run("untyped unions labels", func(t *testing.T) {
		res := executeUntypedBoundary(t, idx, `MATCH (r:requirement {id: "REQ-B1"})-[]->(n) RETURN n.id AS nid;`)
		got := make([]string, 0, len(res.Rows))
		for _, row := range res.Rows {
			got = append(got, row["nid"].(string))
		}
		require.ElementsMatch(t, []string{"GOAL-B1", "CRIT-B1"}, got)
	})
}

func TestPlanAST_KindOnlyMatchStaysKindScan(t *testing.T) {
	idx := untypedPathBoundaryIndex(t)
	ast, err := traversal.ParseZPARQL(`MATCH (r:requirement) RETURN r.id;`)
	require.NoError(t, err)
	plan, err := traversal.NewQueryPlanner(idx).PlanAST(ast)
	require.NoError(t, err)
	require.Equal(t, traversal.OpKindScan, traversal.PlanScanRoot(plan).Type)
}

func TestParseZPARQL_UntypedPathRejectsUnclosedEdge(t *testing.T) {
	_, err := traversal.ParseZPARQL(`MATCH (r:requirement)-[]->(g:goal RETURN r.id;`)
	require.Error(t, err)
}
