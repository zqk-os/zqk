package query

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// CLI indexed query must bind UNWIND then MATCH list elements onto MATCH rows
// (BLI-1797708672324833500-54ff276f / PRI-1797708678707351000-74c12934).

func TestExecuteIndexedQuery_UnwindThenMatchBindsListElementsOntoMatchRows(t *testing.T) {
	idx := traversal.NewGraphIndex()
	idx.AddNode("GOAL-UMCLI-1", "goal", map[string]any{"id": "GOAL-UMCLI-1"})

	ast, err := traversal.ParseZPARQL(`UNWIND ["alpha", "beta"] AS x MATCH (g:goal) RETURN x, g.id;`)
	require.NoError(t, err)

	res, _, err := ExecuteIndexedQuery(context.Background(), idx, ast)
	require.NoError(t, err)
	require.Len(t, res.Rows, 2)
	require.Equal(t, "alpha", res.Rows[0]["x"])
	require.Equal(t, "GOAL-UMCLI-1", res.Rows[0]["g.id"])
	require.Equal(t, "beta", res.Rows[1]["x"])
	require.Equal(t, "GOAL-UMCLI-1", res.Rows[1]["g.id"])
}
