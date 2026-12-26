package traversal_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// Boundary coverage for UNWIND of list literals
// (BLI-1797666871763636000-f033e55a / PRI-1797666915336790000-73ca464b).

func executeUnwindBoundary(t *testing.T, query string) *traversal.QueryResult {
	t.Helper()
	ast, err := traversal.ParseZPARQL(query)
	require.NoError(t, err)
	res, err := traversal.NewQueryExecutor(traversal.NewGraphIndex()).Execute(context.Background(), ast)
	require.NoError(t, err)
	return res
}

func TestParseZPARQL_UnwindBoundaries(t *testing.T) {
	t.Run("non list rejected", func(t *testing.T) {
		_, err := traversal.ParseZPARQL(`UNWIND "alpha" AS x RETURN x;`)
		require.Error(t, err)
	})
	t.Run("empty list rejected", func(t *testing.T) {
		_, err := traversal.ParseZPARQL(`UNWIND [] AS x RETURN x;`)
		require.Error(t, err)
	})
	t.Run("missing AS rejected", func(t *testing.T) {
		_, err := traversal.ParseZPARQL(`UNWIND ["alpha"] RETURN x;`)
		require.Error(t, err)
	})
	t.Run("missing RETURN rejected", func(t *testing.T) {
		_, err := traversal.ParseZPARQL(`UNWIND ["alpha"] AS x;`)
		require.Error(t, err)
	})
	t.Run("match then unwind accepted", func(t *testing.T) {
		ast, err := traversal.ParseZPARQL(`MATCH (g:goal) UNWIND ["alpha"] AS x RETURN x;`)
		require.NoError(t, err)
		require.NotNil(t, ast.Unwind)
		require.Equal(t, "x", ast.Unwind.Variable)
	})
}

func TestExecute_UnwindLimitKeepsPrefix(t *testing.T) {
	res := executeUnwindBoundary(t, `UNWIND ["alpha", "beta", "gamma"] AS x RETURN x LIMIT 2;`)
	require.Len(t, res.Rows, 2)
	require.Equal(t, "alpha", res.Rows[0]["x"])
	require.Equal(t, "beta", res.Rows[1]["x"])
}
