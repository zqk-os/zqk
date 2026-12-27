package query

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// CLI indexed query must return one aggregate row per non-aggregate key
// (BLI-1798277239710658000-d2bf7f2b / PRI-1798277239622914000-d04d8e55).

func TestExecuteIndexedQuery_AggregatesGroupByProjectedStatus(t *testing.T) {
	idx := traversal.NewGraphIndex()
	for id, status := range map[string]string{"PRI-GRP-1": "complete", "PRI-GRP-2": "archived", "PRI-GRP-3": "complete"} {
		idx.AddNode(id, "priority_plan", map[string]any{"status": status})
	}

	ast, err := traversal.ParseZPARQL(`MATCH (p:priority_plan) RETURN p.status, count(p) ORDER BY p.status`)
	require.NoError(t, err)
	res, _, err := ExecuteIndexedQuery(context.Background(), idx, ast)
	require.NoError(t, err)
	require.Equal(t, []map[string]any{{"p.status": "archived", "p": 1}, {"p.status": "complete", "p": 2}}, res.Rows)
}
