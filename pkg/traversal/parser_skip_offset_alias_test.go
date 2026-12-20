package traversal_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// SKIP must parse as an OFFSET alias and skip leading rows
// (BLI-1797646314107804500-2095a34d / PRI-1797646331515849000-d16cce93).

func skipOffsetAliasIndex() *traversal.GraphIndex {
	idx := traversal.NewGraphIndex()
	idx.AddNode("GOAL-SKIP-1", "goal", map[string]any{"id": "GOAL-SKIP-1", "title": "A"})
	idx.AddNode("GOAL-SKIP-2", "goal", map[string]any{"id": "GOAL-SKIP-2", "title": "B"})
	idx.AddNode("GOAL-SKIP-3", "goal", map[string]any{"id": "GOAL-SKIP-3", "title": "C"})
	return idx
}

func TestParseZPARQL_SkipAliasesOffsetWithoutLimit(t *testing.T) {
	ast, err := traversal.ParseZPARQL(`MATCH (g:goal) RETURN g.id ORDER BY g.id SKIP 1;`)
	require.NoError(t, err)
	require.Equal(t, 0, ast.Limit)
	require.Equal(t, 1, ast.Offset)
}

func TestParseZPARQL_LimitThenSkipAliasesOffset(t *testing.T) {
	ast, err := traversal.ParseZPARQL(`MATCH (g:goal) RETURN g.id ORDER BY g.id LIMIT 2 SKIP 1;`)
	require.NoError(t, err)
	require.Equal(t, 2, ast.Limit)
	require.Equal(t, 1, ast.Offset)
}

func TestExecute_SkipWithoutLimitSkipsLeadingRows(t *testing.T) {
	idx := skipOffsetAliasIndex()
	ast, err := traversal.ParseZPARQL(`MATCH (g:goal) RETURN g.id AS id ORDER BY g.id SKIP 1;`)
	require.NoError(t, err)
	res, err := traversal.NewQueryExecutor(idx).Execute(context.Background(), ast)
	require.NoError(t, err)
	require.Equal(t, []string{"GOAL-SKIP-2", "GOAL-SKIP-3"}, []string{
		res.Rows[0]["id"].(string),
		res.Rows[1]["id"].(string),
	})
}
