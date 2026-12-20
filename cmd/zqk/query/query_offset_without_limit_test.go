package query

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// CLI indexed query must honor OFFSET when LIMIT is omitted
// (BLI-1797638054784059500-7bf6cb28 / PRI-1797638138561621000-5c282ab8).

func TestExecuteIndexedQuery_OffsetWithoutLimitSkipsLeadingRows(t *testing.T) {
	idx := traversal.NewGraphIndex()
	idx.AddNode("BLI-OFF-1", "backlog_item", map[string]any{"id": "BLI-OFF-1"})
	idx.AddNode("BLI-OFF-2", "backlog_item", map[string]any{"id": "BLI-OFF-2"})
	idx.AddNode("BLI-OFF-3", "backlog_item", map[string]any{"id": "BLI-OFF-3"})

	ast, err := traversal.ParseZPARQL(
		`MATCH (b:backlog_item) RETURN b.id AS id ORDER BY b.id OFFSET 1;`,
	)
	require.NoError(t, err)

	res, _, err := ExecuteIndexedQuery(context.Background(), idx, ast)
	require.NoError(t, err)
	require.Len(t, res.Rows, 2)
	require.Equal(t, "BLI-OFF-2", res.Rows[0]["id"])
	require.Equal(t, "BLI-OFF-3", res.Rows[1]["id"])
}
