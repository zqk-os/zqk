package traversal_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// Boundary coverage for UNION of MATCH RETURN arms
// (BLI-1797661253480748000-52baecd4 / PRI-1797661276741195000-655da632).

func unionBoundaryIndex() *traversal.GraphIndex {
	idx := traversal.NewGraphIndex()
	idx.AddNode("GOAL-UNIONB-1", "goal", map[string]any{"id": "GOAL-UNIONB-1"})
	idx.AddNode("REQ-UNIONB-1", "requirement", map[string]any{"id": "REQ-UNIONB-1"})
	return idx
}

func executeUnionBoundary(t *testing.T, query string) *traversal.QueryResult {
	t.Helper()
	ast, err := traversal.ParseZPARQL(query)
	require.NoError(t, err)
	res, err := traversal.NewQueryExecutor(unionBoundaryIndex()).Execute(context.Background(), ast)
	require.NoError(t, err)
	return res
}

func TestParseZPARQL_UnionBoundaries(t *testing.T) {
	t.Run("union all rejected", func(t *testing.T) {
		_, err := traversal.ParseZPARQL(`MATCH (g:goal) RETURN g.id AS id UNION ALL MATCH (r:requirement) RETURN r.id AS id;`)
		require.Error(t, err)
	})
	t.Run("union without second match rejected", func(t *testing.T) {
		_, err := traversal.ParseZPARQL(`MATCH (g:goal) RETURN g.id AS id UNION RETURN g.id AS id;`)
		require.Error(t, err)
	})
	t.Run("match return without union still parses", func(t *testing.T) {
		ast, err := traversal.ParseZPARQL(`MATCH (g:goal) RETURN g.id AS id;`)
		require.NoError(t, err)
		require.Empty(t, ast.Union)
	})
}

func TestExecute_UnionDropsDuplicateRows(t *testing.T) {
	res := executeUnionBoundary(t, `MATCH (g:goal) RETURN g.id AS id UNION MATCH (g:goal) RETURN g.id AS id;`)
	require.Len(t, res.Rows, 1)
	require.Equal(t, "GOAL-UNIONB-1", res.Rows[0]["id"])
}

func TestExecute_UnionMismatchedHeadersFailClosed(t *testing.T) {
	ast, err := traversal.ParseZPARQL(`MATCH (g:goal) RETURN g.id AS id UNION MATCH (r:requirement) RETURN r.id AS rid;`)
	require.NoError(t, err)
	_, err = traversal.NewQueryExecutor(unionBoundaryIndex()).Execute(context.Background(), ast)
	require.Error(t, err)
}
