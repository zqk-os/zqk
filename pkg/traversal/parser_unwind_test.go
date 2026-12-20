package traversal_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// UNWIND of list literals must bind each element for RETURN
// (BLI-1797666871763635500-0643821a / PRI-1797666915336790000-73ca464b).

func TestParseZPARQL_UnwindListLiteral(t *testing.T) {
	ast, err := traversal.ParseZPARQL(`UNWIND ["alpha", "beta"] AS x RETURN x;`)
	require.NoError(t, err)
	require.NotNil(t, ast.Unwind)
	require.Equal(t, "x", ast.Unwind.Variable)
	require.Equal(t, []any{"alpha", "beta"}, ast.Unwind.List)
}

func TestExecute_UnwindListLiteralReturnsEachElement(t *testing.T) {
	idx := traversal.NewGraphIndex()
	ast, err := traversal.ParseZPARQL(`UNWIND ["alpha", "beta"] AS x RETURN x;`)
	require.NoError(t, err)
	res, err := traversal.NewQueryExecutor(idx).Execute(context.Background(), ast)
	require.NoError(t, err)
	require.Len(t, res.Rows, 2)
	require.Equal(t, "alpha", res.Rows[0]["x"])
	require.Equal(t, "beta", res.Rows[1]["x"])
}
