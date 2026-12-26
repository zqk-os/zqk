package traversal_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// CONTAINS must fail closed on non-string property values
// (BLI-1797686103232527000-0ccd338d / PRI-1797686119591797000-d2bd8a57).

func TestExecute_ContainsNonStringPropertyFailsClosed(t *testing.T) {
	idx := traversal.NewGraphIndex()
	idx.AddNode("GOAL-CONTAINS-N", "goal", map[string]any{"id": "GOAL-CONTAINS-N", "score": 12})

	ast, err := traversal.ParseZPARQL(`MATCH (n:goal) WHERE n.score CONTAINS "1" RETURN n.id;`)
	require.NoError(t, err)

	_, err = traversal.NewQueryExecutor(idx).Execute(context.Background(), ast)
	require.Error(t, err)
}
