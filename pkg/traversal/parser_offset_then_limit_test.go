package traversal_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// OFFSET then LIMIT must parse, skip leading rows, then cap the page
// (BLI-1797646427288301500-3f3ecfdd / PRI-1797646447143822000-9b67dcab).

func offsetThenLimitIndex() *traversal.GraphIndex {
	idx := traversal.NewGraphIndex()
	idx.AddNode("GOAL-OTL-1", "goal", map[string]any{"id": "GOAL-OTL-1", "title": "A"})
	idx.AddNode("GOAL-OTL-2", "goal", map[string]any{"id": "GOAL-OTL-2", "title": "B"})
	idx.AddNode("GOAL-OTL-3", "goal", map[string]any{"id": "GOAL-OTL-3", "title": "C"})
	idx.AddNode("GOAL-OTL-4", "goal", map[string]any{"id": "GOAL-OTL-4", "title": "D"})
	return idx
}

func assertParseLimitOffset(t *testing.T, query string, wantLimit, wantOffset int) {
	t.Helper()
	ast, err := traversal.ParseZPARQL(query)
	require.NoError(t, err)
	require.Equal(t, wantLimit, ast.Limit)
	require.Equal(t, wantOffset, ast.Offset)
}

func TestParseZPARQL_OffsetThenLimit(t *testing.T) {
	assertParseLimitOffset(t, `MATCH (g:goal) RETURN g.id ORDER BY g.id OFFSET 1 LIMIT 2;`, 2, 1)
	assertParseLimitOffset(t, `MATCH (g:goal) RETURN g.id ORDER BY g.id SKIP 1 LIMIT 2;`, 2, 1)
}

func TestExecute_OffsetThenLimitSkipsThenCaps(t *testing.T) {
	idx := offsetThenLimitIndex()
	ast, err := traversal.ParseZPARQL(`MATCH (g:goal) RETURN g.id AS id ORDER BY g.id OFFSET 1 LIMIT 2;`)
	require.NoError(t, err)
	res, err := traversal.NewQueryExecutor(idx).Execute(context.Background(), ast)
	require.NoError(t, err)
	require.Equal(t, []string{"GOAL-OTL-2", "GOAL-OTL-3"}, []string{
		res.Rows[0]["id"].(string),
		res.Rows[1]["id"].(string),
	})
}
