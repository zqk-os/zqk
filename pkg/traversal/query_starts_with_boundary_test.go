package traversal_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// STARTS WITH must fail closed on non-string property values
// (BLI-1797669018658985000-96a8f14c / PRI-1797669063203311000-d0990df0).

func TestExecute_StartsWithNonStringPropertyFailsClosed(t *testing.T) {
	idx := traversal.NewGraphIndex()
	idx.AddNode("GOAL-STARTS-N", "goal", map[string]any{"id": "GOAL-STARTS-N", "score": 12})

	ast, err := traversal.ParseZPARQL(`MATCH (n:goal) WHERE n.score STARTS WITH "1" RETURN n.id;`)
	require.NoError(t, err)

	_, err = traversal.NewQueryExecutor(idx).Execute(context.Background(), ast)
	require.Error(t, err)
}
