package query

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// CLI indexed query must compare timestamps chronologically against date literals
// (BLI-1798277239714881000-1e36f24d / PRI-1798277239622914000-d04d8e55).

func TestExecuteIndexedQuery_TimestampComparisonIsChronological(t *testing.T) {
	idx := traversal.NewGraphIndex()
	idx.AddNode("PRI-TS-BEFORE", "priority_plan", map[string]any{"created_at": "2026-12-25T23:59:59Z"})
	idx.AddNode("PRI-TS-WEST", "priority_plan", map[string]any{"created_at": "2026-12-25T20:00:00-08:00"})
	idx.AddNode("PRI-TS-EAST", "priority_plan", map[string]any{"created_at": "2026-12-26T05:00:00+09:00"})

	ast, err := traversal.ParseZPARQL(`MATCH (p:priority_plan) WHERE p.created_at >= '2026-12-26' RETURN p.id`)
	require.NoError(t, err)
	res, _, err := ExecuteIndexedQuery(context.Background(), idx, ast)
	require.NoError(t, err)
	require.Equal(t, []map[string]any{{"p.id": "PRI-TS-WEST"}}, res.Rows)
}
