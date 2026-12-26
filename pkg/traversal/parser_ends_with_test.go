package traversal_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// ENDS WITH must keep rows whose string property suffix matches
// (BLI-1797677392806690500-6ce8daf5 / PRI-1797677409661756000-3be799f6).

func endsWithIndex() *traversal.GraphIndex {
	idx := traversal.NewGraphIndex()
	idx.AddNode("GOAL-ENDS-1", "goal", map[string]any{"id": "GOAL-ENDS-1"})
	idx.AddNode("REQ-ENDS-1", "requirement", map[string]any{"id": "REQ-ENDS-1"})
	return idx
}

func TestParseZPARQL_EndsWithPredicate(t *testing.T) {
	ast, err := traversal.ParseZPARQL(`MATCH (g:goal) WHERE g.id ENDS WITH "1" RETURN g.id;`)
	require.NoError(t, err)
	require.NotNil(t, ast.Where)
}

func TestExecute_EndsWithKeepsMatchingSuffix(t *testing.T) {
	idx := endsWithIndex()
	ast, err := traversal.ParseZPARQL(`MATCH (n) WHERE n.id ENDS WITH "1" RETURN n.id;`)
	require.NoError(t, err)
	res, err := traversal.NewQueryExecutor(idx).Execute(context.Background(), ast)
	require.NoError(t, err)
	require.Len(t, res.Rows, 2)
}
