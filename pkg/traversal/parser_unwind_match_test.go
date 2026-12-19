package traversal_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// UNWIND then MATCH must bind each list element onto MATCH rows
// (BLI-1797708672324833500-54ff276f / PRI-1797708678707351000-74c12934).

func unwindMatchIndex() *traversal.GraphIndex {
	idx := traversal.NewGraphIndex()
	idx.AddNode("GOAL-UM-1", "goal", map[string]any{"id": "GOAL-UM-1"})
	idx.AddNode("GOAL-UM-2", "goal", map[string]any{"id": "GOAL-UM-2"})
	return idx
}

func executeUnwindMatch(t *testing.T, idx *traversal.GraphIndex, query string) []map[string]any {
	t.Helper()
	ast, err := traversal.ParseZPARQL(query)
	require.NoError(t, err)
	res, err := traversal.NewQueryExecutor(idx).Execute(context.Background(), ast)
	require.NoError(t, err)
	return res.Rows
}

func TestParseZPARQL_UnwindThenMatch(t *testing.T) {
	ast, err := traversal.ParseZPARQL(`UNWIND ["alpha", "beta"] AS x MATCH (g:goal) RETURN x, g.id;`)
	require.NoError(t, err)
	require.NotNil(t, ast.Unwind)
	require.Equal(t, "x", ast.Unwind.Variable)
	require.Equal(t, []any{"alpha", "beta"}, ast.Unwind.List)
	require.NotEmpty(t, ast.Patterns)
}

func TestExecute_UnwindThenMatchBindsEachElement(t *testing.T) {
	rows := executeUnwindMatch(t, unwindMatchIndex(), `UNWIND ["alpha", "beta"] AS x MATCH (n:goal) WHERE n.id = "GOAL-UM-1" RETURN x, n.id;`)
	require.Len(t, rows, 2)
	require.Equal(t, "alpha", rows[0]["x"])
	require.Equal(t, "GOAL-UM-1", rows[0]["n.id"])
	require.Equal(t, "beta", rows[1]["x"])
	require.Equal(t, "GOAL-UM-1", rows[1]["n.id"])
}

func TestExecute_UnwindThenMatchCartesianBindsEveryPair(t *testing.T) {
	rows := executeUnwindMatch(t, unwindMatchIndex(), `UNWIND ["alpha", "beta"] AS x MATCH (n:goal) RETURN n.id, x;`)
	require.Len(t, rows, 4)

	got := map[string][]string{}
	for _, row := range rows {
		id, _ := row["n.id"].(string)
		val, _ := row["x"].(string)
		got[id] = append(got[id], val)
	}
	require.Equal(t, []string{"alpha", "beta"}, got["GOAL-UM-1"])
	require.Equal(t, []string{"alpha", "beta"}, got["GOAL-UM-2"])
}
