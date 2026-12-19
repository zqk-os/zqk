package traversal_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// Boundary coverage for WITH between MATCH and RETURN
// (BLI-1797646543036465000-d9d2f168 / PRI-1797646562034526000-b93e9d54).

func withClauseBoundaryIndex() *traversal.GraphIndex {
	idx := traversal.NewGraphIndex()
	idx.AddNode("GOAL-WITHB-1", "goal", map[string]any{"id": "GOAL-WITHB-1"})
	idx.AddNode("GOAL-WITHB-2", "goal", map[string]any{"id": "GOAL-WITHB-2"})
	return idx
}

func TestParseZPARQL_WithClauseBoundaries(t *testing.T) {
	t.Run("identity with keeps node binding", func(t *testing.T) {
		ast, err := traversal.ParseZPARQL(`MATCH (g:goal) WITH g RETURN g.id;`)
		require.NoError(t, err)
		require.Len(t, ast.With, 1)
		require.Equal(t, "g", ast.With[0].Variable)
	})
	t.Run("unbound with variable rejected", func(t *testing.T) {
		_, err := traversal.ParseZPARQL(`MATCH (g:goal) WITH x RETURN x;`)
		require.Error(t, err)
		require.Contains(t, err.Error(), "WITH")
	})
	t.Run("dropped match variable rejected in return", func(t *testing.T) {
		_, err := traversal.ParseZPARQL(`MATCH (g:goal) WITH g.id AS id RETURN g.id;`)
		require.Error(t, err)
	})
	t.Run("match return without with still parses", func(t *testing.T) {
		ast, err := traversal.ParseZPARQL(`MATCH (g:goal) RETURN g.id;`)
		require.NoError(t, err)
		require.Empty(t, ast.With)
	})
	t.Run("missing with projection rejected", func(t *testing.T) {
		_, err := traversal.ParseZPARQL(`MATCH (g:goal) WITH RETURN g.id;`)
		require.Error(t, err)
	})
}

func TestExecute_WithClauseIdentityKeepsNodeProjection(t *testing.T) {
	idx := withClauseBoundaryIndex()
	ast, err := traversal.ParseZPARQL(`MATCH (g:goal) WITH g RETURN g.id AS id ORDER BY id;`)
	require.NoError(t, err)
	res, err := traversal.NewQueryExecutor(idx).Execute(context.Background(), ast)
	require.NoError(t, err)
	require.Equal(t, []string{"GOAL-WITHB-1", "GOAL-WITHB-2"}, []string{
		res.Rows[0]["id"].(string),
		res.Rows[1]["id"].(string),
	})
}
