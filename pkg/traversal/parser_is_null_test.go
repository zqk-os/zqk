package traversal_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// IS NULL must keep rows whose property is missing or null
// (BLI-1797685771552819500-56a116e2 / PRI-1797685791717145000-6698d8a0).

func isNullIndex() *traversal.GraphIndex {
	idx := traversal.NewGraphIndex()
	idx.AddNode("GOAL-NULL-1", "goal", map[string]any{"id": "GOAL-NULL-1"})
	idx.AddNode("GOAL-NULL-2", "goal", map[string]any{"id": "GOAL-NULL-2", "note": "present"})
	return idx
}

func executeIsNull(t *testing.T, idx *traversal.GraphIndex, query string) []map[string]any {
	t.Helper()
	ast, err := traversal.ParseZPARQL(query)
	require.NoError(t, err)
	res, err := traversal.NewQueryExecutor(idx).Execute(context.Background(), ast)
	require.NoError(t, err)
	return res.Rows
}

func TestParseZPARQL_IsNullPredicate(t *testing.T) {
	ast, err := traversal.ParseZPARQL(`MATCH (g:goal) WHERE g.note IS NULL RETURN g.id;`)
	require.NoError(t, err)
	require.NotNil(t, ast.Where)
}

func TestExecute_IsNullKeepsMissingProperty(t *testing.T) {
	rows := executeIsNull(t, isNullIndex(), `MATCH (n) WHERE n.note IS NULL RETURN n.id;`)
	require.Len(t, rows, 1)
	require.Equal(t, "GOAL-NULL-1", rows[0]["n.id"])
}
