package query

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// CLI indexed query must not match unset fields with ordering comparisons
// (BLI-1798277239701498000-7aa98465 / PRI-1798277239622914000-d04d8e55).

func TestExecuteIndexedQuery_OrderingComparisonSkipsUnsetFields(t *testing.T) {
	idx := traversal.NewGraphIndex()
	idx.AddNode("PRI-ORDER-SET", "priority_plan", map[string]any{"active_order": 100001})
	idx.AddNode("PRI-ORDER-NULL", "priority_plan", map[string]any{"active_order": nil})
	idx.AddNode("PRI-ORDER-MISSING", "priority_plan", map[string]any{"status": "complete"})

	for _, query := range []string{
		`MATCH (p:priority_plan) WHERE p.active_order >= 100000 RETURN p.id`,
		`MATCH (p:priority_plan) WHERE NOT (p.active_order < 100000) RETURN p.id`,
	} {
		ast, err := traversal.ParseZPARQL(query)
		require.NoError(t, err)
		res, _, err := ExecuteIndexedQuery(context.Background(), idx, ast)
		require.NoError(t, err)
		require.Equal(t, []map[string]any{{"p.id": "PRI-ORDER-SET"}}, res.Rows, query)
	}
}
