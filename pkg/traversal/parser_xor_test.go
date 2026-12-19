package traversal_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// XOR must keep rows where exactly one combined predicate is true
// (BLI-1797700665877400500-46239541 / PRI-1797700671895504000-d6ad2fe9).

func xorIndex() *traversal.GraphIndex {
	idx := traversal.NewGraphIndex()
	idx.AddNode("GOAL-XOR-1", "goal", map[string]any{"id": "GOAL-XOR-1", "status": "complete", "note": "x"})
	idx.AddNode("GOAL-XOR-2", "goal", map[string]any{"id": "GOAL-XOR-2", "status": "complete", "note": "y"})
	idx.AddNode("GOAL-XOR-3", "goal", map[string]any{"id": "GOAL-XOR-3", "status": "archived", "note": "x"})
	return idx
}

func executeXor(t *testing.T, idx *traversal.GraphIndex, query string) []map[string]any {
	t.Helper()
	ast, err := traversal.ParseZPARQL(query)
	require.NoError(t, err)
	res, err := traversal.NewQueryExecutor(idx).Execute(context.Background(), ast)
	require.NoError(t, err)
	return res.Rows
}

func TestParseZPARQL_XorPredicate(t *testing.T) {
	ast, err := traversal.ParseZPARQL(`MATCH (g:goal) WHERE g.status = "complete" XOR g.note = "x" RETURN g.id;`)
	require.NoError(t, err)
	require.NotNil(t, ast.Where)
}

func TestExecute_XorKeepsExactlyOneTruePredicate(t *testing.T) {
	rows := executeXor(t, xorIndex(), `MATCH (n) WHERE n.status = "complete" XOR n.note = "x" RETURN n.id;`)
	require.Len(t, rows, 2)
	got := map[string]bool{}
	for _, row := range rows {
		got[row["n.id"].(string)] = true
	}
	require.True(t, got["GOAL-XOR-2"])
	require.True(t, got["GOAL-XOR-3"])
	require.False(t, got["GOAL-XOR-1"])
}
