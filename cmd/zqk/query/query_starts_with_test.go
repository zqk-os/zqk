package query

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// CLI indexed query must honor STARTS WITH prefixes
// (BLI-1797669018658984500-4a49185e / PRI-1797669063203311000-d0990df0).

func TestExecuteIndexedQuery_StartsWithKeepsMatchingPrefix(t *testing.T) {
	idx := traversal.NewGraphIndex()
	idx.AddNode("GOAL-STARTSCLI-1", "goal", map[string]any{"id": "GOAL-STARTSCLI-1"})
	idx.AddNode("REQ-STARTSCLI-1", "requirement", map[string]any{"id": "REQ-STARTSCLI-1"})

	ast, err := traversal.ParseZPARQL(`MATCH (n) WHERE n.id STARTS WITH "GOAL" RETURN n.id;`)
	require.NoError(t, err)

	res, _, err := ExecuteIndexedQuery(context.Background(), idx, ast)
	require.NoError(t, err)
	require.Len(t, res.Rows, 1)
	require.Equal(t, "GOAL-STARTSCLI-1", res.Rows[0]["n.id"])
}
