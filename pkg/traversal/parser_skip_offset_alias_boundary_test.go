package traversal_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// Boundary coverage for SKIP as an OFFSET alias
// (BLI-1797646314107805000-50e25163 / PRI-1797646331515849000-d16cce93).

func skipBoundaryIndex() *traversal.GraphIndex {
	idx := traversal.NewGraphIndex()
	idx.AddNode("GOAL-SKIPB-1", "goal", map[string]any{"id": "GOAL-SKIPB-1"})
	idx.AddNode("GOAL-SKIPB-2", "goal", map[string]any{"id": "GOAL-SKIPB-2"})
	return idx
}

func TestParseZPARQL_SkipOffsetAliasBoundaries(t *testing.T) {
	t.Run("zero skip", func(t *testing.T) {
		ast, err := traversal.ParseZPARQL(`MATCH (g:goal) RETURN g.id SKIP 0;`)
		require.NoError(t, err)
		require.Equal(t, 0, ast.Offset)
		require.Equal(t, 0, ast.Limit)
	})
	t.Run("offset still parses", func(t *testing.T) {
		ast, err := traversal.ParseZPARQL(`MATCH (g:goal) RETURN g.id OFFSET 1;`)
		require.NoError(t, err)
		require.Equal(t, 1, ast.Offset)
	})
	t.Run("negative skip rejected", func(t *testing.T) {
		_, err := traversal.ParseZPARQL(`MATCH (g:goal) RETURN g.id SKIP -1;`)
		require.Error(t, err)
		require.Contains(t, err.Error(), "SKIP")
	})
	t.Run("missing skip value rejected", func(t *testing.T) {
		_, err := traversal.ParseZPARQL(`MATCH (g:goal) RETURN g.id SKIP;`)
		require.Error(t, err)
	})
}

func TestExecute_SkipPastEndReturnsEmpty(t *testing.T) {
	idx := skipBoundaryIndex()
	ast, err := traversal.ParseZPARQL(`MATCH (g:goal) RETURN g.id AS id ORDER BY g.id SKIP 9;`)
	require.NoError(t, err)
	res, err := traversal.NewQueryExecutor(idx).Execute(context.Background(), ast)
	require.NoError(t, err)
	require.Empty(t, res.Rows)
}
