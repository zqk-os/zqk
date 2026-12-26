package query

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// CLI indexed query must honor =~ full-string regex matches
// (BLI-1797700639212622500-f687eebe / PRI-1797700645684726000-700dd396).

func TestExecuteIndexedQuery_RegexKeepsMatchingProperty(t *testing.T) {
	idx := traversal.NewGraphIndex()
	idx.AddNode("GOAL-REGEXCLI-1", "goal", map[string]any{"id": "GOAL-REGEXCLI-1"})
	idx.AddNode("REQ-REGEXCLI-1", "requirement", map[string]any{"id": "REQ-REGEXCLI-1"})

	ast, err := traversal.ParseZPARQL(`MATCH (n) WHERE n.id =~ "GOAL.*" RETURN n.id;`)
	require.NoError(t, err)

	res, _, err := ExecuteIndexedQuery(context.Background(), idx, ast)
	require.NoError(t, err)
	require.Len(t, res.Rows, 1)
	require.Equal(t, "GOAL-REGEXCLI-1", res.Rows[0]["n.id"])
}
