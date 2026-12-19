package traversal_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// Regex must fail closed on invalid patterns and non-string property values
// (BLI-1797700639212623000-0966dc48 / PRI-1797700645684726000-700dd396).

func TestExecute_RegexInvalidPatternFailsClosed(t *testing.T) {
	idx := traversal.NewGraphIndex()
	idx.AddNode("GOAL-REGEX-B", "goal", map[string]any{"id": "GOAL-REGEX-B"})

	ast, err := traversal.ParseZPARQL(`MATCH (n:goal) WHERE n.id =~ "[" RETURN n.id;`)
	require.NoError(t, err)

	_, err = traversal.NewQueryExecutor(idx).Execute(context.Background(), ast)
	require.Error(t, err)
}

func TestExecute_RegexNonStringPropertyFailsClosed(t *testing.T) {
	idx := traversal.NewGraphIndex()
	idx.AddNode("GOAL-REGEX-N", "goal", map[string]any{"id": "GOAL-REGEX-N", "score": 12})

	ast, err := traversal.ParseZPARQL(`MATCH (n:goal) WHERE n.score =~ "1" RETURN n.id;`)
	require.NoError(t, err)

	_, err = traversal.NewQueryExecutor(idx).Execute(context.Background(), ast)
	require.Error(t, err)
}

func TestExecute_RegexDropsNonMatchingProperty(t *testing.T) {
	rows := executeRegex(t, regexIndex(), `MATCH (n) WHERE n.id =~ "REQ.*" RETURN n.id;`)
	require.Len(t, rows, 1)
	require.Equal(t, "REQ-REGEX-1", rows[0]["n.id"])
}
