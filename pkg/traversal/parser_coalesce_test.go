package traversal_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// coalesce must return the first non-null argument
// (BLI-1797712467169639500-30555b08 / PRI-1797712476914221000-1b53c240).

func coalesceIndex() *traversal.GraphIndex {
	idx := traversal.NewGraphIndex()
	idx.AddNode("GOAL-CO-1", "goal", map[string]any{"id": "GOAL-CO-1", "note": "present"})
	idx.AddNode("GOAL-CO-2", "goal", map[string]any{"id": "GOAL-CO-2"})
	return idx
}

func executeCoalesce(t *testing.T, idx *traversal.GraphIndex, query string) []map[string]any {
	t.Helper()
	ast, err := traversal.ParseZPARQL(query)
	require.NoError(t, err)
	res, err := traversal.NewQueryExecutor(idx).Execute(context.Background(), ast)
	require.NoError(t, err)
	return res.Rows
}

func TestParseZPARQL_CoalesceProjection(t *testing.T) {
	ast, err := traversal.ParseZPARQL(`MATCH (g:goal) RETURN coalesce(g.note, "none") AS note;`)
	require.NoError(t, err)
	require.Len(t, ast.Returns, 1)
	require.NotNil(t, ast.Returns[0].Coalesce)
	require.Equal(t, "note", ast.Returns[0].Alias)
}

func TestExecute_CoalesceReturnsFirstNonNull(t *testing.T) {
	rows := executeCoalesce(t, coalesceIndex(), `MATCH (g:goal) WHERE g.id = "GOAL-CO-2" RETURN coalesce(g.note, "none") AS note;`)
	require.Len(t, rows, 1)
	require.Equal(t, "none", rows[0]["note"])
}

func TestExecute_CoalesceKeepsPresentValue(t *testing.T) {
	rows := executeCoalesce(t, coalesceIndex(), `MATCH (g:goal) WHERE g.id = "GOAL-CO-1" RETURN coalesce(g.note, "none") AS note;`)
	require.Len(t, rows, 1)
	require.Equal(t, "present", rows[0]["note"])
}
