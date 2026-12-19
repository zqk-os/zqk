package traversal_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// Boundary coverage for MATCH then UNWIND
// (BLI-1797677376334042000-875e51f2 / PRI-1797677408014206000-c438c359).

func TestParseZPARQL_MatchThenUnwindBoundaries(t *testing.T) {
	t.Run("non list rejected", func(t *testing.T) {
		_, err := traversal.ParseZPARQL(`MATCH (g:goal) UNWIND "alpha" AS x RETURN x;`)
		require.Error(t, err)
	})
	t.Run("empty list rejected", func(t *testing.T) {
		_, err := traversal.ParseZPARQL(`MATCH (g:goal) UNWIND [] AS x RETURN x;`)
		require.Error(t, err)
	})
	t.Run("missing AS rejected", func(t *testing.T) {
		_, err := traversal.ParseZPARQL(`MATCH (g:goal) UNWIND ["alpha"] RETURN x;`)
		require.Error(t, err)
	})
	t.Run("collected match list remains out of scope", func(t *testing.T) {
		_, err := traversal.ParseZPARQL(`MATCH (g:goal) UNWIND g.id AS x RETURN x;`)
		require.Error(t, err)
	})
}

func TestExecute_MatchThenUnwindEmptyMatchYieldsNoRows(t *testing.T) {
	idx := traversal.NewGraphIndex()
	ast, err := traversal.ParseZPARQL(`MATCH (g:goal) UNWIND ["alpha"] AS x RETURN x;`)
	require.NoError(t, err)
	res, err := traversal.NewQueryExecutor(idx).Execute(context.Background(), ast)
	require.NoError(t, err)
	require.Empty(t, res.Rows)
}

func TestExecute_MatchThenUnwindLimitKeepsPrefix(t *testing.T) {
	idx := matchUnwindIndex()
	ast, err := traversal.ParseZPARQL(`MATCH (g:goal) UNWIND ["alpha", "beta"] AS x RETURN g.id, x LIMIT 3;`)
	require.NoError(t, err)
	res, err := traversal.NewQueryExecutor(idx).Execute(context.Background(), ast)
	require.NoError(t, err)
	require.Len(t, res.Rows, 3)
}
