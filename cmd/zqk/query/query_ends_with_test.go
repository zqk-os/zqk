package query

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// CLI indexed query must honor ENDS WITH suffixes
// (BLI-1797677392806690500-6ce8daf5 / PRI-1797677409661756000-3be799f6).

func TestExecuteIndexedQuery_EndsWithKeepsMatchingSuffix(t *testing.T) {
	idx := traversal.NewGraphIndex()
	idx.AddNode("GOAL-ENDSCL-1", "goal", map[string]any{"id": "GOAL-ENDSCL-1"})
	idx.AddNode("REQ-ENDSCL-1", "requirement", map[string]any{"id": "REQ-ENDSCL-1"})

	ast, err := traversal.ParseZPARQL(`MATCH (n) WHERE n.id ENDS WITH "1" RETURN n.id;`)
	require.NoError(t, err)

	res, _, err := ExecuteIndexedQuery(context.Background(), idx, ast)
	require.NoError(t, err)
	require.Len(t, res.Rows, 2)
}
