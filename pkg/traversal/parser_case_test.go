package traversal_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// CASE WHEN must project the matching THEN value
// (BLI-1797677193229943500-e5c005fe / PRI-1797677231561323000-22e61ef6).

func caseIndex() *traversal.GraphIndex {
	idx := traversal.NewGraphIndex()
	idx.AddNode("GOAL-CASE-1", "goal", map[string]any{"id": "GOAL-CASE-1"})
	idx.AddNode("REQ-CASE-1", "requirement", map[string]any{"id": "REQ-CASE-1"})
	return idx
}

func TestParseZPARQL_CaseWhenThenElse(t *testing.T) {
	ast, err := traversal.ParseZPARQL(`MATCH (n) RETURN CASE WHEN n.id STARTS WITH "GOAL" THEN "goal" ELSE "other" END AS kind;`)
	require.NoError(t, err)
	require.Len(t, ast.Returns, 1)
	require.Equal(t, "kind", ast.Returns[0].Alias)
}

func TestExecute_CaseWhenProjectsMatchingThen(t *testing.T) {
	idx := caseIndex()
	ast, err := traversal.ParseZPARQL(`MATCH (n) RETURN CASE WHEN n.id STARTS WITH "GOAL" THEN "goal" ELSE "other" END AS kind, n.id;`)
	require.NoError(t, err)
	res, err := traversal.NewQueryExecutor(idx).Execute(context.Background(), ast)
	require.NoError(t, err)
	require.Len(t, res.Rows, 2)

	got := map[string]string{}
	for _, row := range res.Rows {
		id, _ := row["n.id"].(string)
		kind, _ := row["kind"].(string)
		got[id] = kind
	}
	require.Equal(t, "goal", got["GOAL-CASE-1"])
	require.Equal(t, "other", got["REQ-CASE-1"])
}
