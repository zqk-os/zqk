package query

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// CLI indexed query must honor CASE WHEN projections
// (BLI-1797677193229943500-e5c005fe / PRI-1797677231561323000-22e61ef6).

func TestExecuteIndexedQuery_CaseWhenProjectsMatchingThen(t *testing.T) {
	idx := traversal.NewGraphIndex()
	idx.AddNode("GOAL-CASECLI-1", "goal", map[string]any{"id": "GOAL-CASECLI-1"})
	idx.AddNode("REQ-CASECLI-1", "requirement", map[string]any{"id": "REQ-CASECLI-1"})

	ast, err := traversal.ParseZPARQL(`MATCH (n) RETURN CASE WHEN n.id STARTS WITH "GOAL" THEN "goal" ELSE "other" END AS kind, n.id;`)
	require.NoError(t, err)

	res, _, err := ExecuteIndexedQuery(context.Background(), idx, ast)
	require.NoError(t, err)
	require.Len(t, res.Rows, 2)

	got := map[string]string{}
	for _, row := range res.Rows {
		id, _ := row["n.id"].(string)
		kind, _ := row["kind"].(string)
		got[id] = kind
	}
	require.Equal(t, "goal", got["GOAL-CASECLI-1"])
	require.Equal(t, "other", got["REQ-CASECLI-1"])
}
