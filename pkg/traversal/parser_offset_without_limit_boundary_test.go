package traversal_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// Boundary coverage for OFFSET without LIMIT
// (BLI-1797638054784060000-ec5471b7 / PRI-1797638138561621000-5c282ab8).

func offsetBoundaryIndex() *traversal.GraphIndex {
	idx := traversal.NewGraphIndex()
	idx.AddNode("GOAL-OFFB-1", "goal", map[string]any{"id": "GOAL-OFFB-1"})
	idx.AddNode("GOAL-OFFB-2", "goal", map[string]any{"id": "GOAL-OFFB-2"})
	return idx
}

func TestParseZPARQL_OffsetWithoutLimitBoundaries(t *testing.T) {
	t.Run("zero offset", func(t *testing.T) {
		ast, err := traversal.ParseZPARQL(`MATCH (g:goal) RETURN g.id OFFSET 0;`)
		require.NoError(t, err)
		require.Equal(t, 0, ast.Offset)
		require.Equal(t, 0, ast.Limit)
	})
	t.Run("limit then offset still parses", func(t *testing.T) {
		ast, err := traversal.ParseZPARQL(`MATCH (g:goal) RETURN g.id LIMIT 2 OFFSET 1;`)
		require.NoError(t, err)
		require.Equal(t, 2, ast.Limit)
		require.Equal(t, 1, ast.Offset)
	})
	t.Run("negative offset rejected", func(t *testing.T) {
		_, err := traversal.ParseZPARQL(`MATCH (g:goal) RETURN g.id OFFSET -1;`)
		require.Error(t, err)
	})
	t.Run("missing offset value rejected", func(t *testing.T) {
		_, err := traversal.ParseZPARQL(`MATCH (g:goal) RETURN g.id OFFSET;`)
		require.Error(t, err)
	})
}

func TestExecute_OffsetWithoutLimitPastEndReturnsEmpty(t *testing.T) {
	idx := offsetBoundaryIndex()
	ast, err := traversal.ParseZPARQL(`MATCH (g:goal) RETURN g.id AS id ORDER BY g.id OFFSET 9;`)
	require.NoError(t, err)
	res, err := traversal.NewQueryExecutor(idx).Execute(context.Background(), ast)
	require.NoError(t, err)
	require.Empty(t, res.Rows)
}
