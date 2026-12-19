package traversal_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// Boundary coverage for OFFSET before LIMIT
// (BLI-1797646427288302000-111114a6 / PRI-1797646447143822000-9b67dcab).

func offsetThenLimitBoundaryIndex() *traversal.GraphIndex {
	idx := traversal.NewGraphIndex()
	idx.AddNode("GOAL-OTLB-1", "goal", map[string]any{"id": "GOAL-OTLB-1"})
	idx.AddNode("GOAL-OTLB-2", "goal", map[string]any{"id": "GOAL-OTLB-2"})
	idx.AddNode("GOAL-OTLB-3", "goal", map[string]any{"id": "GOAL-OTLB-3"})
	return idx
}

func TestParseZPARQL_OffsetThenLimitBoundaries(t *testing.T) {
	t.Run("limit then offset still parses", func(t *testing.T) {
		ast, err := traversal.ParseZPARQL(`MATCH (g:goal) RETURN g.id LIMIT 2 OFFSET 1;`)
		require.NoError(t, err)
		require.Equal(t, 2, ast.Limit)
		require.Equal(t, 1, ast.Offset)
	})
	t.Run("negative offset before limit rejected", func(t *testing.T) {
		_, err := traversal.ParseZPARQL(`MATCH (g:goal) RETURN g.id OFFSET -1 LIMIT 2;`)
		require.Error(t, err)
		require.Contains(t, err.Error(), "OFFSET")
	})
	t.Run("non-positive limit after offset rejected", func(t *testing.T) {
		_, err := traversal.ParseZPARQL(`MATCH (g:goal) RETURN g.id OFFSET 1 LIMIT 0;`)
		require.Error(t, err)
		require.Contains(t, err.Error(), "LIMIT")
	})
	t.Run("missing limit after offset rejected", func(t *testing.T) {
		_, err := traversal.ParseZPARQL(`MATCH (g:goal) RETURN g.id OFFSET 1 LIMIT;`)
		require.Error(t, err)
	})
	t.Run("duplicate limit after offset rejected", func(t *testing.T) {
		_, err := traversal.ParseZPARQL(`MATCH (g:goal) RETURN g.id OFFSET 1 LIMIT 2 LIMIT 1;`)
		require.Error(t, err)
	})
}

func TestExecute_OffsetThenLimitPastEndReturnsEmpty(t *testing.T) {
	idx := offsetThenLimitBoundaryIndex()
	ast, err := traversal.ParseZPARQL(`MATCH (g:goal) RETURN g.id AS id ORDER BY g.id OFFSET 9 LIMIT 2;`)
	require.NoError(t, err)
	res, err := traversal.NewQueryExecutor(idx).Execute(context.Background(), ast)
	require.NoError(t, err)
	require.Empty(t, res.Rows)
}

func TestExecute_SkipThenLimitSkipsThenCaps(t *testing.T) {
	idx := offsetThenLimitBoundaryIndex()
	ast, err := traversal.ParseZPARQL(`MATCH (g:goal) RETURN g.id AS id ORDER BY g.id SKIP 1 LIMIT 1;`)
	require.NoError(t, err)
	res, err := traversal.NewQueryExecutor(idx).Execute(context.Background(), ast)
	require.NoError(t, err)
	require.Equal(t, []string{"GOAL-OTLB-2"}, []string{res.Rows[0]["id"].(string)})
}
