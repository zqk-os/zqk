package query

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// CLI indexed query must honor IS NOT NULL present properties
// (BLI-1797692721372755500-e7b939f8 / PRI-1797692735741844000-15522d6c).

func TestExecuteIndexedQuery_IsNotNullKeepsPresentProperty(t *testing.T) {
	idx := traversal.NewGraphIndex()
	idx.AddNode("GOAL-NOTNULLCLI-1", "goal", map[string]any{"id": "GOAL-NOTNULLCLI-1"})
	idx.AddNode("GOAL-NOTNULLCLI-2", "goal", map[string]any{"id": "GOAL-NOTNULLCLI-2", "note": "present"})

	ast, err := traversal.ParseZPARQL(`MATCH (n) WHERE n.note IS NOT NULL RETURN n.id;`)
	require.NoError(t, err)

	res, _, err := ExecuteIndexedQuery(context.Background(), idx, ast)
	require.NoError(t, err)
	require.Len(t, res.Rows, 1)
	require.Equal(t, "GOAL-NOTNULLCLI-2", res.Rows[0]["n.id"])
}
