package query

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// CLI indexed query must honor OFFSET before LIMIT
// (BLI-1797646427288301500-3f3ecfdd / PRI-1797646447143822000-9b67dcab).

func TestExecuteIndexedQuery_OffsetThenLimitSkipsThenCaps(t *testing.T) {
	idx := traversal.NewGraphIndex()
	idx.AddNode("BLI-OTL-1", "backlog_item", map[string]any{"id": "BLI-OTL-1"})
	idx.AddNode("BLI-OTL-2", "backlog_item", map[string]any{"id": "BLI-OTL-2"})
	idx.AddNode("BLI-OTL-3", "backlog_item", map[string]any{"id": "BLI-OTL-3"})
	idx.AddNode("BLI-OTL-4", "backlog_item", map[string]any{"id": "BLI-OTL-4"})

	ast, err := traversal.ParseZPARQL(
		`MATCH (b:backlog_item) RETURN b.id AS id ORDER BY b.id OFFSET 1 LIMIT 2;`,
	)
	require.NoError(t, err)

	res, _, err := ExecuteIndexedQuery(context.Background(), idx, ast)
	require.NoError(t, err)
	require.Len(t, res.Rows, 2)
	require.Equal(t, "BLI-OTL-2", res.Rows[0]["id"])
	require.Equal(t, "BLI-OTL-3", res.Rows[1]["id"])
}
