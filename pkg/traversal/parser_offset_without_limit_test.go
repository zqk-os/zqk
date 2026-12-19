package traversal_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// OFFSET without LIMIT must parse and skip leading rows
// (BLI-1797638054784059500-7bf6cb28 / PRI-1797638138561621000-5c282ab8).

func offsetWithoutLimitIndex() *traversal.GraphIndex {
	idx := traversal.NewGraphIndex()
	idx.AddNode("GOAL-OFF-1", "goal", map[string]any{"id": "GOAL-OFF-1", "title": "A"})
	idx.AddNode("GOAL-OFF-2", "goal", map[string]any{"id": "GOAL-OFF-2", "title": "B"})
	idx.AddNode("GOAL-OFF-3", "goal", map[string]any{"id": "GOAL-OFF-3", "title": "C"})
	return idx
}

func TestParseZPARQL_OffsetWithoutLimit(t *testing.T) {
	ast, err := traversal.ParseZPARQL(`MATCH (g:goal) RETURN g.id ORDER BY g.id OFFSET 1;`)
	require.NoError(t, err)
	require.Equal(t, 0, ast.Limit)
	require.Equal(t, 1, ast.Offset)
}

func TestExecute_OffsetWithoutLimitSkipsLeadingRows(t *testing.T) {
	idx := offsetWithoutLimitIndex()
	ast, err := traversal.ParseZPARQL(`MATCH (g:goal) RETURN g.id AS id ORDER BY g.id OFFSET 1;`)
	require.NoError(t, err)
	res, err := traversal.NewQueryExecutor(idx).Execute(context.Background(), ast)
	require.NoError(t, err)
	require.Equal(t, []string{"GOAL-OFF-2", "GOAL-OFF-3"}, []string{
		res.Rows[0]["id"].(string),
		res.Rows[1]["id"].(string),
	})
}
