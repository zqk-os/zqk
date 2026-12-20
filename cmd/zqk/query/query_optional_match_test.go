package query

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// CLI indexed query must honor OPTIONAL MATCH after MATCH
// (BLI-1797653563134176500-c937f723 / PRI-1797653638858184000-be8f09d7).

func TestExecuteIndexedQuery_OptionalMatchKeepsUnmatchedLeftRows(t *testing.T) {
	idx := traversal.NewGraphIndex()
	idx.AddNode("GOAL-OPTCLI-1", "goal", map[string]any{"id": "GOAL-OPTCLI-1"})
	idx.AddNode("GOAL-OPTCLI-2", "goal", map[string]any{"id": "GOAL-OPTCLI-2"})
	idx.AddNode("REQ-OPTCLI-1", "requirement", map[string]any{"id": "REQ-OPTCLI-1"})
	idx.AddEdge("GOAL-OPTCLI-1", "goal_refs", "REQ-OPTCLI-1")

	ast, err := traversal.ParseZPARQL(
		`MATCH (g:goal) OPTIONAL MATCH (g)-[:goal_refs]->(r:requirement) RETURN g.id AS gid, r.id AS rid ORDER BY gid;`,
	)
	require.NoError(t, err)

	res, _, err := ExecuteIndexedQuery(context.Background(), idx, ast)
	require.NoError(t, err)
	require.Len(t, res.Rows, 2)
	require.Equal(t, "GOAL-OPTCLI-1", res.Rows[0]["gid"])
	require.Equal(t, "REQ-OPTCLI-1", res.Rows[0]["rid"])
	require.Equal(t, "GOAL-OPTCLI-2", res.Rows[1]["gid"])
	require.Nil(t, res.Rows[1]["rid"])
}
