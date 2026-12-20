package traversal_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// Boundary coverage for OPTIONAL MATCH after MATCH
// (BLI-1797653563134177000-5bee3237 / PRI-1797653638858184000-be8f09d7).

func optionalMatchBoundaryIndex() *traversal.GraphIndex {
	idx := traversal.NewGraphIndex()
	idx.AddNode("GOAL-OPTB-1", "goal", map[string]any{"id": "GOAL-OPTB-1"})
	idx.AddNode("REQ-OPTB-1", "requirement", map[string]any{"id": "REQ-OPTB-1"})
	idx.AddEdge("GOAL-OPTB-1", "goal_refs", "REQ-OPTB-1")
	return idx
}

func TestParseZPARQL_OptionalMatchBoundaries(t *testing.T) {
	t.Run("query start optional match rejected", func(t *testing.T) {
		_, err := traversal.ParseZPARQL(`OPTIONAL MATCH (g:goal) RETURN g.id;`)
		require.Error(t, err)
	})
	t.Run("optional without match rejected", func(t *testing.T) {
		_, err := traversal.ParseZPARQL(`MATCH (g:goal) OPTIONAL RETURN g.id;`)
		require.Error(t, err)
	})
	t.Run("unbound optional variable rejected", func(t *testing.T) {
		_, err := traversal.ParseZPARQL(`MATCH (g:goal) OPTIONAL MATCH (g)-[:goal_refs]->(r:requirement) RETURN missing;`)
		require.Error(t, err)
	})
	t.Run("match return without optional still parses", func(t *testing.T) {
		ast, err := traversal.ParseZPARQL(`MATCH (g:goal) RETURN g.id;`)
		require.NoError(t, err)
		require.Empty(t, ast.OptionalPatterns)
	})
	t.Run("optional match then with alias parses", func(t *testing.T) {
		ast, err := traversal.ParseZPARQL(`MATCH (g:goal) OPTIONAL MATCH (g)-[:goal_refs]->(r:requirement) WITH g.id AS id RETURN id;`)
		require.NoError(t, err)
		require.Len(t, ast.OptionalPatterns, 1)
		require.Len(t, ast.With, 1)
	})
	t.Run("where after optional match parses", func(t *testing.T) {
		ast, err := traversal.ParseZPARQL(`MATCH (g:goal) OPTIONAL MATCH (g)-[:goal_refs]->(r:requirement) WHERE g.id = "GOAL-OPTB-1" RETURN g.id, r.id;`)
		require.NoError(t, err)
		require.Len(t, ast.OptionalPatterns, 1)
		require.NotNil(t, ast.Where)
	})
	t.Run("duplicate where around optional match rejected", func(t *testing.T) {
		_, err := traversal.ParseZPARQL(`MATCH (g:goal) WHERE g.id = "GOAL-OPTB-1" OPTIONAL MATCH (g)-[:goal_refs]->(r:requirement) WHERE r.id = "REQ-OPTB-1" RETURN g.id;`)
		require.Error(t, err)
	})
}

func executeOptionalMatchBoundary(t *testing.T, idx *traversal.GraphIndex, query string) *traversal.QueryResult {
	t.Helper()
	ast, err := traversal.ParseZPARQL(query)
	require.NoError(t, err)
	res, err := traversal.NewQueryExecutor(idx).Execute(context.Background(), ast)
	require.NoError(t, err)
	return res
}

func assertSingleJoinedOptionalHop(t *testing.T, res *traversal.QueryResult) {
	t.Helper()
	require.Len(t, res.Rows, 1)
	require.Equal(t, "GOAL-OPTB-1", res.Rows[0]["gid"])
	require.Equal(t, "REQ-OPTB-1", res.Rows[0]["rid"])
}

func TestExecute_OptionalMatchJoinsWhenHopExists(t *testing.T) {
	res := executeOptionalMatchBoundary(t, optionalMatchBoundaryIndex(),
		`MATCH (g:goal) OPTIONAL MATCH (g)-[:goal_refs]->(r:requirement) RETURN g.id AS gid, r.id AS rid;`)
	assertSingleJoinedOptionalHop(t, res)
}

func TestExecute_OptionalMatchWhereAfterHopFiltersOptionalProperty(t *testing.T) {
	idx := optionalMatchBoundaryIndex()
	idx.AddNode("GOAL-OPTB-2", "goal", map[string]any{"id": "GOAL-OPTB-2"})
	res := executeOptionalMatchBoundary(t, idx,
		`MATCH (g:goal) OPTIONAL MATCH (g)-[:goal_refs]->(r:requirement) WHERE r.id = "REQ-OPTB-1" RETURN g.id AS gid, r.id AS rid;`)
	assertSingleJoinedOptionalHop(t, res)
}
