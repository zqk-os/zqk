package traversal_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// IS NOT EMPTY must keep rows whose property is present and non-empty
// (BLI-1797716527147602500-ef0aa015 / PRI-1797716533384704000-2b99089a).

func isNotEmptyIndex() *traversal.GraphIndex {
	idx := traversal.NewGraphIndex()
	idx.AddNode("GOAL-NONEMPTY-1", "goal", map[string]any{"id": "GOAL-NONEMPTY-1"})
	idx.AddNode("GOAL-NONEMPTY-2", "goal", map[string]any{"id": "GOAL-NONEMPTY-2", "note": ""})
	idx.AddNode("GOAL-NONEMPTY-3", "goal", map[string]any{"id": "GOAL-NONEMPTY-3", "note": "present"})
	return idx
}

func executeIsNotEmpty(t *testing.T, idx *traversal.GraphIndex, query string) []map[string]any {
	t.Helper()
	ast, err := traversal.ParseZPARQL(query)
	require.NoError(t, err)
	res, err := traversal.NewQueryExecutor(idx).Execute(context.Background(), ast)
	require.NoError(t, err)
	return res.Rows
}

func TestParseZPARQL_IsNotEmptyPredicate(t *testing.T) {
	ast, err := traversal.ParseZPARQL(`MATCH (g:goal) WHERE g.note IS NOT EMPTY RETURN g.id;`)
	require.NoError(t, err)
	require.NotNil(t, ast.Where)
}

func TestExecute_IsNotEmptyKeepsPresentNonEmptyProperty(t *testing.T) {
	rows := executeIsNotEmpty(t, isNotEmptyIndex(), `MATCH (n) WHERE n.note IS NOT EMPTY RETURN n.id;`)
	require.Len(t, rows, 1)
	require.Equal(t, "GOAL-NONEMPTY-3", rows[0]["n.id"])
}
