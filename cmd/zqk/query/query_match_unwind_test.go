package query

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// CLI indexed query must bind MATCH then UNWIND list elements onto MATCH rows
// (BLI-1797677376334041500-29f02786 / PRI-1797677408014206000-c438c359).

func TestExecuteIndexedQuery_MatchThenUnwindBindsListElementsOntoMatchRows(t *testing.T) {
	idx := traversal.NewGraphIndex()
	idx.AddNode("GOAL-MUCLI-1", "goal", map[string]any{"id": "GOAL-MUCLI-1"})

	ast, err := traversal.ParseZPARQL(`MATCH (g:goal) UNWIND ["alpha", "beta"] AS x RETURN x;`)
	require.NoError(t, err)

	res, _, err := ExecuteIndexedQuery(context.Background(), idx, ast)
	require.NoError(t, err)
	require.Len(t, res.Rows, 2)
	require.Equal(t, "alpha", res.Rows[0]["x"])
	require.Equal(t, "beta", res.Rows[1]["x"])
}
