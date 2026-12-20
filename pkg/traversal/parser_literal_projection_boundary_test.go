package traversal_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// Malformed literal projections fail closed
// (BLI-1797735982570944000-6d149bdc / PRI-1797735996226218000-4ddf8b56).

func TestParseZPARQL_MalformedLiteralProjectionsFailClosed(t *testing.T) {
	cases := map[string]string{
		"unclosed double-quoted string":               `MATCH (b:backlog_item) RETURN "literal LIMIT 1;`,
		"unclosed single-quoted string":               `MATCH (b:backlog_item) RETURN 'literal LIMIT 1;`,
		"number with two decimal points":              `MATCH (b:backlog_item) RETURN 1.2.3;`,
		"number with trailing decimal point":          `MATCH (b:backlog_item) RETURN 1.;`,
		"negative number with trailing decimal point": `MATCH (b:backlog_item) RETURN -1.;`,
		"integer overflow":                            `MATCH (b:backlog_item) RETURN 999999999999999999999999999999;`,
		"bare minus":                                  `MATCH (b:backlog_item) RETURN -;`,
		"list literal projection out of scope":        `MATCH (b:backlog_item) RETURN ["a", "b"];`,
		"malformed list literal projection":           `MATCH (b:backlog_item) RETURN ["a",];`,
		"map literal projection out of scope":         `MATCH (b:backlog_item) RETURN {id: "a"};`,
		"literal alias without name":                  `MATCH (b:backlog_item) RETURN "literal" AS;`,
		"literal alias that is not an identifier":     `MATCH (b:backlog_item) RETURN "literal" AS "name";`,
		"adjacent literal without comma":              `MATCH (b:backlog_item) RETURN "literal" 42;`,
		"string literal followed by property access":  `MATCH (b:backlog_item) RETURN "literal".id;`,
	}
	for name, query := range cases {
		t.Run(name, func(t *testing.T) {
			ast, err := traversal.ParseZPARQL(query)
			require.Error(t, err)
			require.Nil(t, ast)
			require.Contains(t, err.Error(), traversal.ErrCodeZPARQLSyntaxError)
		})
	}
}

func TestExecute_ValidLiteralProjectionAfterMalformedQuery(t *testing.T) {
	_, err := traversal.ParseZPARQL(`MATCH (b:backlog_item) RETURN "literal LIMIT 1;`)
	require.Error(t, err)

	ast, err := traversal.ParseZPARQL(`MATCH (b:backlog_item) RETURN "literal" AS tag LIMIT 1;`)
	require.NoError(t, err)
	idx := traversal.NewGraphIndex()
	idx.AddNode("BLI-LIT-RECOVER", "backlog_item", map[string]any{"id": "BLI-LIT-RECOVER"})
	res, err := traversal.NewQueryExecutor(idx).Execute(context.Background(), ast)
	require.NoError(t, err)
	require.Len(t, res.Rows, 1)
	require.Equal(t, "literal", res.Rows[0]["tag"])
}

func TestExecute_LiteralProjectionWithNoMatchesReturnsNoRows(t *testing.T) {
	ast, err := traversal.ParseZPARQL(`MATCH (b:backlog_item) WHERE b.id = "missing" RETURN "literal" AS tag, null AS missing;`)
	require.NoError(t, err)
	res, err := traversal.NewQueryExecutor(traversal.NewGraphIndex()).Execute(context.Background(), ast)
	require.NoError(t, err)
	require.Empty(t, res.Rows)
	require.Equal(t, []string{"tag", "missing"}, res.Headers)
}
