package traversal_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// OPTIONAL MATCH after MATCH must keep left rows when the hop is missing
// (BLI-1797653563134176500-c937f723 / PRI-1797653638858184000-be8f09d7).

func optionalMatchIndex() *traversal.GraphIndex {
	idx := traversal.NewGraphIndex()
	idx.AddNode("GOAL-OPT-1", "goal", map[string]any{"id": "GOAL-OPT-1"})
	idx.AddNode("GOAL-OPT-2", "goal", map[string]any{"id": "GOAL-OPT-2"})
	idx.AddNode("REQ-OPT-1", "requirement", map[string]any{"id": "REQ-OPT-1"})
	idx.AddEdge("GOAL-OPT-1", "goal_refs", "REQ-OPT-1")
	return idx
}

func TestParseZPARQL_OptionalMatchAfterMatch(t *testing.T) {
	ast, err := traversal.ParseZPARQL(`MATCH (g:goal) OPTIONAL MATCH (g)-[:goal_refs]->(r:requirement) RETURN g.id, r.id;`)
	require.NoError(t, err)
	require.Len(t, ast.Patterns, 1)
	require.Len(t, ast.OptionalPatterns, 1)
	require.Equal(t, "goal_refs", ast.OptionalPatterns[0].Edges[0].EdgeType)
}

func TestExecute_OptionalMatchKeepsUnmatchedLeftRows(t *testing.T) {
	idx := optionalMatchIndex()
	ast, err := traversal.ParseZPARQL(`MATCH (g:goal) OPTIONAL MATCH (g)-[:goal_refs]->(r:requirement) RETURN g.id AS gid, r.id AS rid ORDER BY gid;`)
	require.NoError(t, err)
	res, err := traversal.NewQueryExecutor(idx).Execute(context.Background(), ast)
	require.NoError(t, err)
	require.Len(t, res.Rows, 2)
	require.Equal(t, "GOAL-OPT-1", res.Rows[0]["gid"])
	require.Equal(t, "REQ-OPT-1", res.Rows[0]["rid"])
	require.Equal(t, "GOAL-OPT-2", res.Rows[1]["gid"])
	require.Nil(t, res.Rows[1]["rid"])
}
