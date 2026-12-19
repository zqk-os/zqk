package query

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// CLI indexed query must honor a WITH alias between MATCH and RETURN
// (BLI-1797646543036464500-b0a771c3 / PRI-1797646562034526000-b93e9d54).

func TestExecuteIndexedQuery_WithClauseAliasProjectsBoundID(t *testing.T) {
	idx := traversal.NewGraphIndex()
	idx.AddNode("BLI-WITH-1", "backlog_item", map[string]any{"id": "BLI-WITH-1"})
	idx.AddNode("BLI-WITH-2", "backlog_item", map[string]any{"id": "BLI-WITH-2"})

	ast, err := traversal.ParseZPARQL(
		`MATCH (b:backlog_item) WITH b.id AS id RETURN id ORDER BY id;`,
	)
	require.NoError(t, err)

	res, _, err := ExecuteIndexedQuery(context.Background(), idx, ast)
	require.NoError(t, err)
	require.Len(t, res.Rows, 2)
	require.Equal(t, "BLI-WITH-1", res.Rows[0]["id"])
	require.Equal(t, "BLI-WITH-2", res.Rows[1]["id"])
}
