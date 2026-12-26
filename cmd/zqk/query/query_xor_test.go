package query

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// CLI indexed query must honor XOR exclusive-or predicates
// (BLI-1797700665877400500-46239541 / PRI-1797700671895504000-d6ad2fe9).

func TestExecuteIndexedQuery_XorKeepsExactlyOneTruePredicate(t *testing.T) {
	idx := traversal.NewGraphIndex()
	idx.AddNode("GOAL-XORCLI-1", "goal", map[string]any{"id": "GOAL-XORCLI-1", "status": "complete", "note": "x"})
	idx.AddNode("GOAL-XORCLI-2", "goal", map[string]any{"id": "GOAL-XORCLI-2", "status": "complete", "note": "y"})

	ast, err := traversal.ParseZPARQL(`MATCH (n) WHERE n.status = "complete" XOR n.note = "x" RETURN n.id;`)
	require.NoError(t, err)

	res, _, err := ExecuteIndexedQuery(context.Background(), idx, ast)
	require.NoError(t, err)
	require.Len(t, res.Rows, 1)
	require.Equal(t, "GOAL-XORCLI-2", res.Rows[0]["n.id"])
}
