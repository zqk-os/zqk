package query

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// CLI indexed query must honor UNION of MATCH RETURN arms
// (BLI-1797661253480747500-fa6941f7 / PRI-1797661276741195000-655da632).

func TestExecuteIndexedQuery_UnionConcatenatesDistinctRows(t *testing.T) {
	idx := traversal.NewGraphIndex()
	idx.AddNode("GOAL-UNIONCLI-1", "goal", map[string]any{"id": "GOAL-UNIONCLI-1"})
	idx.AddNode("REQ-UNIONCLI-1", "requirement", map[string]any{"id": "REQ-UNIONCLI-1"})

	ast, err := traversal.ParseZPARQL(
		`MATCH (g:goal) RETURN g.id AS id UNION MATCH (r:requirement) RETURN r.id AS id;`,
	)
	require.NoError(t, err)

	res, _, err := ExecuteIndexedQuery(context.Background(), idx, ast)
	require.NoError(t, err)
	ids := make([]string, 0, len(res.Rows))
	for _, row := range res.Rows {
		ids = append(ids, row["id"].(string))
	}
	require.ElementsMatch(t, []string{"GOAL-UNIONCLI-1", "REQ-UNIONCLI-1"}, ids)
}
