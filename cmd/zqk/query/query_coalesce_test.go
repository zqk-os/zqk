package query

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// CLI indexed query must project the first non-null coalesce argument
// (BLI-1797712467169639500-30555b08 / PRI-1797712476914221000-1b53c240).

func TestExecuteIndexedQuery_CoalesceReturnsFirstNonNull(t *testing.T) {
	idx := traversal.NewGraphIndex()
	idx.AddNode("GOAL-COCLI-1", "goal", map[string]any{"id": "GOAL-COCLI-1"})

	ast, err := traversal.ParseZPARQL(`MATCH (g:goal) RETURN coalesce(g.note, "none") AS note;`)
	require.NoError(t, err)

	res, _, err := ExecuteIndexedQuery(context.Background(), idx, ast)
	require.NoError(t, err)
	require.Len(t, res.Rows, 1)
	require.Equal(t, "none", res.Rows[0]["note"])
}
