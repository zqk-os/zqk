package query

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// CLI indexed query must honor IS NULL missing properties
// (BLI-1797685771552819500-56a116e2 / PRI-1797685791717145000-6698d8a0).

func TestExecuteIndexedQuery_IsNullKeepsMissingProperty(t *testing.T) {
	idx := traversal.NewGraphIndex()
	idx.AddNode("GOAL-NULLCLI-1", "goal", map[string]any{"id": "GOAL-NULLCLI-1"})
	idx.AddNode("GOAL-NULLCLI-2", "goal", map[string]any{"id": "GOAL-NULLCLI-2", "note": "present"})

	ast, err := traversal.ParseZPARQL(`MATCH (n) WHERE n.note IS NULL RETURN n.id;`)
	require.NoError(t, err)

	res, _, err := ExecuteIndexedQuery(context.Background(), idx, ast)
	require.NoError(t, err)
	require.Len(t, res.Rows, 1)
	require.Equal(t, "GOAL-NULLCLI-1", res.Rows[0]["n.id"])
}
