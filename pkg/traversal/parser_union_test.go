package traversal_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// UNION of MATCH RETURN arms must concatenate distinct rows
// (BLI-1797661253480747500-fa6941f7 / PRI-1797661276741195000-655da632).

func unionIndex() *traversal.GraphIndex {
	idx := traversal.NewGraphIndex()
	idx.AddNode("GOAL-UNION-1", "goal", map[string]any{"id": "GOAL-UNION-1"})
	idx.AddNode("REQ-UNION-1", "requirement", map[string]any{"id": "REQ-UNION-1"})
	return idx
}

func TestParseZPARQL_UnionMatchReturnArms(t *testing.T) {
	ast, err := traversal.ParseZPARQL(`MATCH (g:goal) RETURN g.id AS id UNION MATCH (r:requirement) RETURN r.id AS id;`)
	require.NoError(t, err)
	require.Len(t, ast.Union, 1)
	require.Equal(t, "requirement", ast.Union[0].Patterns[0].Nodes[0].Kind)
}

func TestExecute_UnionConcatenatesDistinctRows(t *testing.T) {
	idx := unionIndex()
	ast, err := traversal.ParseZPARQL(`MATCH (g:goal) RETURN g.id AS id UNION MATCH (r:requirement) RETURN r.id AS id;`)
	require.NoError(t, err)
	res, err := traversal.NewQueryExecutor(idx).Execute(context.Background(), ast)
	require.NoError(t, err)
	require.Equal(t, []string{"id"}, res.Headers)
	ids := make([]string, 0, len(res.Rows))
	for _, row := range res.Rows {
		ids = append(ids, row["id"].(string))
	}
	require.ElementsMatch(t, []string{"GOAL-UNION-1", "REQ-UNION-1"}, ids)
}
