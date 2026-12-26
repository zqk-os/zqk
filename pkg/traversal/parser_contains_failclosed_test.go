package traversal_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// CONTAINS must keep substring matches for string operands
// (BLI-1797686103232526500-8d72c24d / PRI-1797686119591797000-d2bd8a57).

func containsIndex() *traversal.GraphIndex {
	idx := traversal.NewGraphIndex()
	idx.AddNode("GOAL-CONTAINS-1", "goal", map[string]any{"id": "GOAL-CONTAINS-1"})
	idx.AddNode("REQ-CONTAINS-1", "requirement", map[string]any{"id": "REQ-CONTAINS-1"})
	return idx
}

func executeContains(t *testing.T, idx *traversal.GraphIndex, query string) []map[string]any {
	t.Helper()
	ast, err := traversal.ParseZPARQL(query)
	require.NoError(t, err)
	res, err := traversal.NewQueryExecutor(idx).Execute(context.Background(), ast)
	require.NoError(t, err)
	return res.Rows
}

func TestParseZPARQL_ContainsPredicate(t *testing.T) {
	ast, err := traversal.ParseZPARQL(`MATCH (g:goal) WHERE g.id CONTAINS "GOAL" RETURN g.id;`)
	require.NoError(t, err)
	require.NotNil(t, ast.Where)
}

func TestExecute_ContainsKeepsMatchingSubstring(t *testing.T) {
	rows := executeContains(t, containsIndex(), `MATCH (n) WHERE n.id CONTAINS "GOAL" RETURN n.id;`)
	require.Len(t, rows, 1)
	require.Equal(t, "GOAL-CONTAINS-1", rows[0]["n.id"])
}
