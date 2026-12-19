package traversal_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// MATCH then UNWIND must bind each list element onto MATCH rows
// (BLI-1797677376334041500-29f02786 / PRI-1797677408014206000-c438c359).

func matchUnwindIndex() *traversal.GraphIndex {
	idx := traversal.NewGraphIndex()
	idx.AddNode("GOAL-MU-1", "goal", map[string]any{"id": "GOAL-MU-1"})
	idx.AddNode("GOAL-MU-2", "goal", map[string]any{"id": "GOAL-MU-2"})
	return idx
}

func TestParseZPARQL_MatchThenUnwindListLiteral(t *testing.T) {
	ast, err := traversal.ParseZPARQL(`MATCH (g:goal) UNWIND ["alpha", "beta"] AS x RETURN g.id, x;`)
	require.NoError(t, err)
	require.NotNil(t, ast.Unwind)
	require.Equal(t, "x", ast.Unwind.Variable)
	require.Equal(t, []any{"alpha", "beta"}, ast.Unwind.List)
	require.Len(t, ast.Patterns, 1)
}

func TestExecute_MatchThenUnwindBindsListElementsOntoMatchRows(t *testing.T) {
	idx := matchUnwindIndex()
	ast, err := traversal.ParseZPARQL(`MATCH (g:goal) UNWIND ["alpha", "beta"] AS x RETURN g.id, x;`)
	require.NoError(t, err)
	res, err := traversal.NewQueryExecutor(idx).Execute(context.Background(), ast)
	require.NoError(t, err)
	require.Len(t, res.Rows, 4)

	got := map[string][]string{}
	for _, row := range res.Rows {
		id, _ := row["g.id"].(string)
		val, _ := row["x"].(string)
		got[id] = append(got[id], val)
	}
	require.Equal(t, []string{"alpha", "beta"}, got["GOAL-MU-1"])
	require.Equal(t, []string{"alpha", "beta"}, got["GOAL-MU-2"])
}
