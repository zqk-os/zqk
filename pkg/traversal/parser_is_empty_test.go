package traversal_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// IS EMPTY must keep rows whose property is missing, null, or empty
// (BLI-1797700691916786500-0fb43428 / PRI-1797700698577800000-41b41c6f).

func isEmptyIndex() *traversal.GraphIndex {
	idx := traversal.NewGraphIndex()
	idx.AddNode("GOAL-EMPTY-1", "goal", map[string]any{"id": "GOAL-EMPTY-1"})
	idx.AddNode("GOAL-EMPTY-2", "goal", map[string]any{"id": "GOAL-EMPTY-2", "note": ""})
	idx.AddNode("GOAL-EMPTY-3", "goal", map[string]any{"id": "GOAL-EMPTY-3", "note": "present"})
	return idx
}

func executeIsEmpty(t *testing.T, idx *traversal.GraphIndex, query string) []map[string]any {
	t.Helper()
	ast, err := traversal.ParseZPARQL(query)
	require.NoError(t, err)
	res, err := traversal.NewQueryExecutor(idx).Execute(context.Background(), ast)
	require.NoError(t, err)
	return res.Rows
}

func TestParseZPARQL_IsEmptyPredicate(t *testing.T) {
	ast, err := traversal.ParseZPARQL(`MATCH (g:goal) WHERE g.note IS EMPTY RETURN g.id;`)
	require.NoError(t, err)
	require.NotNil(t, ast.Where)
}

func TestExecute_IsEmptyKeepsMissingAndEmptyProperty(t *testing.T) {
	rows := executeIsEmpty(t, isEmptyIndex(), `MATCH (n) WHERE n.note IS EMPTY RETURN n.id;`)
	require.Len(t, rows, 2)
	got := map[string]bool{}
	for _, row := range rows {
		got[row["n.id"].(string)] = true
	}
	require.True(t, got["GOAL-EMPTY-1"])
	require.True(t, got["GOAL-EMPTY-2"])
	require.False(t, got["GOAL-EMPTY-3"])
}
