package traversal_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// STARTS WITH must keep rows whose string property prefix matches
// (BLI-1797669018658984500-4a49185e / PRI-1797669063203311000-d0990df0).

func startsWithIndex() *traversal.GraphIndex {
	idx := traversal.NewGraphIndex()
	idx.AddNode("GOAL-STARTS-1", "goal", map[string]any{"id": "GOAL-STARTS-1"})
	idx.AddNode("REQ-STARTS-1", "requirement", map[string]any{"id": "REQ-STARTS-1"})
	return idx
}

func TestParseZPARQL_StartsWithPredicate(t *testing.T) {
	ast, err := traversal.ParseZPARQL(`MATCH (g:goal) WHERE g.id STARTS WITH "GOAL" RETURN g.id;`)
	require.NoError(t, err)
	require.NotNil(t, ast.Where)
}

func TestExecute_StartsWithKeepsMatchingPrefix(t *testing.T) {
	idx := startsWithIndex()
	ast, err := traversal.ParseZPARQL(`MATCH (n) WHERE n.id STARTS WITH "GOAL" RETURN n.id;`)
	require.NoError(t, err)
	res, err := traversal.NewQueryExecutor(idx).Execute(context.Background(), ast)
	require.NoError(t, err)
	require.Len(t, res.Rows, 1)
	require.Equal(t, "GOAL-STARTS-1", res.Rows[0]["n.id"])
}
