package traversal_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// A single WITH projection after MATCH must bind aliases for RETURN
// (BLI-1797646543036464500-b0a771c3 / PRI-1797646562034526000-b93e9d54).

func withClauseIndex() *traversal.GraphIndex {
	idx := traversal.NewGraphIndex()
	idx.AddNode("GOAL-WITH-1", "goal", map[string]any{"id": "GOAL-WITH-1", "title": "A"})
	idx.AddNode("GOAL-WITH-2", "goal", map[string]any{"id": "GOAL-WITH-2", "title": "B"})
	return idx
}

func TestParseZPARQL_WithClauseBindsAlias(t *testing.T) {
	ast, err := traversal.ParseZPARQL(`MATCH (g:goal) WITH g.id AS id RETURN id;`)
	require.NoError(t, err)
	require.Len(t, ast.With, 1)
	require.Equal(t, "g", ast.With[0].Variable)
	require.Equal(t, "id", ast.With[0].Property)
	require.Equal(t, "id", ast.With[0].Alias)
	require.Len(t, ast.Returns, 1)
	require.Equal(t, "id", ast.Returns[0].Variable)
}

func TestExecute_WithClauseAliasProjectsBoundID(t *testing.T) {
	idx := withClauseIndex()
	ast, err := traversal.ParseZPARQL(`MATCH (g:goal) WITH g.id AS id RETURN id ORDER BY id;`)
	require.NoError(t, err)
	res, err := traversal.NewQueryExecutor(idx).Execute(context.Background(), ast)
	require.NoError(t, err)
	require.Equal(t, []string{"GOAL-WITH-1", "GOAL-WITH-2"}, []string{
		res.Rows[0]["id"].(string),
		res.Rows[1]["id"].(string),
	})
}
