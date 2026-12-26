package query

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// CLI indexed query must honor CONTAINS substring matches
// (BLI-1797686103232526500-8d72c24d / PRI-1797686119591797000-d2bd8a57).

func TestExecuteIndexedQuery_ContainsKeepsMatchingSubstring(t *testing.T) {
	idx := traversal.NewGraphIndex()
	idx.AddNode("GOAL-CONTAINSCLI-1", "goal", map[string]any{"id": "GOAL-CONTAINSCLI-1"})
	idx.AddNode("REQ-CONTAINSCLI-1", "requirement", map[string]any{"id": "REQ-CONTAINSCLI-1"})

	ast, err := traversal.ParseZPARQL(`MATCH (n) WHERE n.id CONTAINS "GOAL" RETURN n.id;`)
	require.NoError(t, err)

	res, _, err := ExecuteIndexedQuery(context.Background(), idx, ast)
	require.NoError(t, err)
	require.Len(t, res.Rows, 1)
	require.Equal(t, "GOAL-CONTAINSCLI-1", res.Rows[0]["n.id"])
}
