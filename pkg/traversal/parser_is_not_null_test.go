package traversal_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// IS NOT NULL must keep rows whose property is present and non-null
// (BLI-1797692721372755500-e7b939f8 / PRI-1797692735741844000-15522d6c).

func isNotNullIndex() *traversal.GraphIndex {
	idx := traversal.NewGraphIndex()
	idx.AddNode("GOAL-NOTNULL-1", "goal", map[string]any{"id": "GOAL-NOTNULL-1"})
	idx.AddNode("GOAL-NOTNULL-2", "goal", map[string]any{"id": "GOAL-NOTNULL-2", "note": "present"})
	return idx
}

func executeIsNotNull(t *testing.T, idx *traversal.GraphIndex, query string) []map[string]any {
	t.Helper()
	ast, err := traversal.ParseZPARQL(query)
	require.NoError(t, err)
	res, err := traversal.NewQueryExecutor(idx).Execute(context.Background(), ast)
	require.NoError(t, err)
	return res.Rows
}

func TestParseZPARQL_IsNotNullPredicate(t *testing.T) {
	ast, err := traversal.ParseZPARQL(`MATCH (g:goal) WHERE g.note IS NOT NULL RETURN g.id;`)
	require.NoError(t, err)
	require.NotNil(t, ast.Where)
}

func TestExecute_IsNotNullKeepsPresentProperty(t *testing.T) {
	rows := executeIsNotNull(t, isNotNullIndex(), `MATCH (n) WHERE n.note IS NOT NULL RETURN n.id;`)
	require.Len(t, rows, 1)
	require.Equal(t, "GOAL-NOTNULL-2", rows[0]["n.id"])
}
