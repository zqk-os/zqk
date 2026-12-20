package query

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// CLI indexed query must honor IS NOT EMPTY present non-empty properties
// (BLI-1797716527147602500-ef0aa015 / PRI-1797716533384704000-2b99089a).

func TestExecuteIndexedQuery_IsNotEmptyKeepsPresentNonEmptyProperty(t *testing.T) {
	idx := traversal.NewGraphIndex()
	idx.AddNode("GOAL-INECLI-1", "goal", map[string]any{"id": "GOAL-INECLI-1", "note": "present"})
	idx.AddNode("GOAL-INECLI-2", "goal", map[string]any{"id": "GOAL-INECLI-2"})

	ast, err := traversal.ParseZPARQL(`MATCH (n) WHERE n.note IS NOT EMPTY RETURN n.id;`)
	require.NoError(t, err)

	res, _, err := ExecuteIndexedQuery(context.Background(), idx, ast)
	require.NoError(t, err)
	require.Len(t, res.Rows, 1)
	require.Equal(t, "GOAL-INECLI-1", res.Rows[0]["n.id"])
}
