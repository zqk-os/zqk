package traversal_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// ENDS WITH must fail closed on non-string property values
// (BLI-1797677392806691000-5873a3b0 / PRI-1797677409661756000-3be799f6).

func TestExecute_EndsWithNonStringPropertyFailsClosed(t *testing.T) {
	idx := traversal.NewGraphIndex()
	idx.AddNode("GOAL-ENDS-N", "goal", map[string]any{"id": "GOAL-ENDS-N", "score": 12})

	ast, err := traversal.ParseZPARQL(`MATCH (n:goal) WHERE n.score ENDS WITH "2" RETURN n.id;`)
	require.NoError(t, err)

	_, err = traversal.NewQueryExecutor(idx).Execute(context.Background(), ast)
	require.Error(t, err)
}
