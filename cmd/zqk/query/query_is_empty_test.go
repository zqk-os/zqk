package query

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// CLI indexed query must honor IS EMPTY missing or empty properties
// (BLI-1797700691916786500-0fb43428 / PRI-1797700698577800000-41b41c6f).

func TestExecuteIndexedQuery_IsEmptyKeepsMissingAndEmptyProperty(t *testing.T) {
	idx := traversal.NewGraphIndex()
	idx.AddNode("GOAL-EMPTYCLI-1", "goal", map[string]any{"id": "GOAL-EMPTYCLI-1"})
	idx.AddNode("GOAL-EMPTYCLI-2", "goal", map[string]any{"id": "GOAL-EMPTYCLI-2", "note": "present"})

	ast, err := traversal.ParseZPARQL(`MATCH (n) WHERE n.note IS EMPTY RETURN n.id;`)
	require.NoError(t, err)

	res, _, err := ExecuteIndexedQuery(context.Background(), idx, ast)
	require.NoError(t, err)
	require.Len(t, res.Rows, 1)
	require.Equal(t, "GOAL-EMPTYCLI-1", res.Rows[0]["n.id"])
}
