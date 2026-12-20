package query

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// CLI indexed query must honor UNWIND of list literals
// (BLI-1797666871763635500-0643821a / PRI-1797666915336790000-73ca464b).

func TestExecuteIndexedQuery_UnwindListLiteralReturnsEachElement(t *testing.T) {
	idx := traversal.NewGraphIndex()
	ast, err := traversal.ParseZPARQL(`UNWIND ["alpha", "beta"] AS x RETURN x;`)
	require.NoError(t, err)

	res, _, err := ExecuteIndexedQuery(context.Background(), idx, ast)
	require.NoError(t, err)
	require.Len(t, res.Rows, 2)
	require.Equal(t, "alpha", res.Rows[0]["x"])
	require.Equal(t, "beta", res.Rows[1]["x"])
}
