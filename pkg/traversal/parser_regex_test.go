package traversal_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// Regex must keep rows whose string property matches the regular expression
// (BLI-1797700639212622500-f687eebe / PRI-1797700645684726000-700dd396).

func regexIndex() *traversal.GraphIndex {
	idx := traversal.NewGraphIndex()
	idx.AddNode("GOAL-REGEX-1", "goal", map[string]any{"id": "GOAL-REGEX-1"})
	idx.AddNode("REQ-REGEX-1", "requirement", map[string]any{"id": "REQ-REGEX-1"})
	return idx
}

func executeRegex(t *testing.T, idx *traversal.GraphIndex, query string) []map[string]any {
	t.Helper()
	ast, err := traversal.ParseZPARQL(query)
	require.NoError(t, err)
	res, err := traversal.NewQueryExecutor(idx).Execute(context.Background(), ast)
	require.NoError(t, err)
	return res.Rows
}

func TestParseZPARQL_RegexPredicate(t *testing.T) {
	ast, err := traversal.ParseZPARQL(`MATCH (g:goal) WHERE g.id =~ "GOAL.*" RETURN g.id;`)
	require.NoError(t, err)
	require.NotNil(t, ast.Where)
}

func TestExecute_RegexKeepsMatchingProperty(t *testing.T) {
	rows := executeRegex(t, regexIndex(), `MATCH (n) WHERE n.id =~ "GOAL.*" RETURN n.id;`)
	require.Len(t, rows, 1)
	require.Equal(t, "GOAL-REGEX-1", rows[0]["n.id"])
}
