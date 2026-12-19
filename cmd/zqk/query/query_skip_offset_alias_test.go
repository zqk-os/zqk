package query

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// CLI indexed query must honor SKIP as an OFFSET alias
// (BLI-1797646314107804500-2095a34d / PRI-1797646331515849000-d16cce93).

func TestExecuteIndexedQuery_SkipWithoutLimitSkipsLeadingRows(t *testing.T) {
	idx := traversal.NewGraphIndex()
	idx.AddNode("BLI-SKIP-1", "backlog_item", map[string]any{"id": "BLI-SKIP-1"})
	idx.AddNode("BLI-SKIP-2", "backlog_item", map[string]any{"id": "BLI-SKIP-2"})
	idx.AddNode("BLI-SKIP-3", "backlog_item", map[string]any{"id": "BLI-SKIP-3"})

	ast, err := traversal.ParseZPARQL(
		`MATCH (b:backlog_item) RETURN b.id AS id ORDER BY b.id SKIP 1;`,
	)
	require.NoError(t, err)

	res, _, err := ExecuteIndexedQuery(context.Background(), idx, ast)
	require.NoError(t, err)
	require.Len(t, res.Rows, 2)
	require.Equal(t, "BLI-SKIP-2", res.Rows[0]["id"])
	require.Equal(t, "BLI-SKIP-3", res.Rows[1]["id"])
}
