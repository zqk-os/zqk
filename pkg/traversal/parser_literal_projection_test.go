package traversal_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// RETURN must project string, number, boolean, and null literals
// (BLI-1797735982570943500-252f6d99 / PRI-1797735996226218000-4ddf8b56).

func literalProjectionIndex() *traversal.GraphIndex {
	idx := traversal.NewGraphIndex()
	idx.AddNode("BLI-LIT-1", "backlog_item", map[string]any{"id": "BLI-LIT-1", "status": "planned"})
	idx.AddNode("BLI-LIT-2", "backlog_item", map[string]any{"id": "BLI-LIT-2", "status": "planned"})
	return idx
}

func executeLiteralProjection(t *testing.T, query string) *traversal.QueryResult {
	t.Helper()
	ast, err := traversal.ParseZPARQL(query)
	require.NoError(t, err)
	res, err := traversal.NewQueryExecutor(literalProjectionIndex()).Execute(context.Background(), ast)
	require.NoError(t, err)
	return res
}

func TestParseZPARQL_LiteralProjections(t *testing.T) {
	ast, err := traversal.ParseZPARQL(`MATCH (b:backlog_item) RETURN "literal" LIMIT 1;`)
	require.NoError(t, err)
	require.Len(t, ast.Returns, 1)
	require.True(t, ast.Returns[0].IsLiteral)
	require.Equal(t, "literal", ast.Returns[0].Literal)
	require.Equal(t, `"literal"`, ast.Returns[0].Expression)
}

func TestExecute_StringLiteralProjection(t *testing.T) {
	res := executeLiteralProjection(t, `MATCH (b:backlog_item) RETURN "literal" LIMIT 1;`)
	require.Equal(t, []string{`"literal"`}, res.Headers)
	require.Len(t, res.Rows, 1)
	require.Equal(t, "literal", res.Rows[0][`"literal"`])

	single := executeLiteralProjection(t, `MATCH (b:backlog_item) RETURN 'literal' AS label LIMIT 1;`)
	require.Equal(t, []string{"label"}, single.Headers)
	require.Len(t, single.Rows, 1)
	require.Equal(t, "literal", single.Rows[0]["label"])

	empty := executeLiteralProjection(t, `MATCH (b:backlog_item) RETURN "" AS blank LIMIT 1;`)
	require.Len(t, empty.Rows, 1)
	require.Equal(t, "", empty.Rows[0]["blank"])
}

func TestExecute_NumberLiteralProjections(t *testing.T) {
	res := executeLiteralProjection(t, `MATCH (b:backlog_item) RETURN 42 AS whole, -7 AS negative, 3.5 AS fraction, -0.25 AS negfrac LIMIT 1;`)
	require.Equal(t, []string{"whole", "negative", "fraction", "negfrac"}, res.Headers)
	require.Len(t, res.Rows, 1)
	require.Equal(t, 42, res.Rows[0]["whole"])
	require.Equal(t, -7, res.Rows[0]["negative"])
	require.Equal(t, 3.5, res.Rows[0]["fraction"])
	require.Equal(t, -0.25, res.Rows[0]["negfrac"])

	bare := executeLiteralProjection(t, `MATCH (b:backlog_item) RETURN 42 LIMIT 1;`)
	require.Equal(t, []string{"42"}, bare.Headers)
	require.Equal(t, 42, bare.Rows[0]["42"])
}

func TestExecute_BooleanAndNullLiteralProjections(t *testing.T) {
	res := executeLiteralProjection(t, `MATCH (b:backlog_item) RETURN true AS yes, FALSE AS no, null AS missing, NULL AS absent LIMIT 1;`)
	require.Equal(t, []string{"yes", "no", "missing", "absent"}, res.Headers)
	require.Len(t, res.Rows, 1)
	require.Equal(t, true, res.Rows[0]["yes"])
	require.Equal(t, false, res.Rows[0]["no"])
	require.Contains(t, res.Rows[0], "missing")
	require.Nil(t, res.Rows[0]["missing"])
	require.Contains(t, res.Rows[0], "absent")
	require.Nil(t, res.Rows[0]["absent"])

	bare := executeLiteralProjection(t, `MATCH (b:backlog_item) RETURN TRUE, null LIMIT 1;`)
	require.Equal(t, []string{"TRUE", "null"}, bare.Headers)
	require.Equal(t, true, bare.Rows[0]["TRUE"])
	require.Nil(t, bare.Rows[0]["null"])
}

func TestExecute_LiteralProjectionBesideProperties(t *testing.T) {
	res := executeLiteralProjection(t, `MATCH (b:backlog_item) RETURN b.id, "literal" AS tag, 1 AS one ORDER BY b.id;`)
	require.Equal(t, []string{"b.id", "tag", "one"}, res.Headers)
	require.Len(t, res.Rows, 2)
	for _, row := range res.Rows {
		require.Equal(t, "literal", row["tag"])
		require.Equal(t, 1, row["one"])
		require.NotEmpty(t, row["b.id"])
	}
	require.Equal(t, "BLI-LIT-1", res.Rows[0]["b.id"])
	require.Equal(t, "BLI-LIT-2", res.Rows[1]["b.id"])
}

func TestExecute_DistinctLiteralProjection(t *testing.T) {
	res := executeLiteralProjection(t, `MATCH (b:backlog_item) RETURN DISTINCT "literal" AS tag;`)
	require.Len(t, res.Rows, 1)
	require.Equal(t, "literal", res.Rows[0]["tag"])
}

func TestExecute_LiteralProjectionWithAggregate(t *testing.T) {
	res := executeLiteralProjection(t, `MATCH (b:backlog_item) RETURN count(*) AS total, "literal" AS tag, null AS missing;`)
	require.Len(t, res.Rows, 1)
	require.Equal(t, 2, res.Rows[0]["total"])
	require.Equal(t, "literal", res.Rows[0]["tag"])
	require.Contains(t, res.Rows[0], "missing")
	require.Nil(t, res.Rows[0]["missing"])
}

func TestExecute_UnwindLiteralProjection(t *testing.T) {
	res := executeLiteralProjection(t, `UNWIND ["alpha", "beta"] AS x RETURN x, "literal" AS tag, false AS flag, null AS missing;`)
	require.Len(t, res.Rows, 2)
	require.Equal(t, "alpha", res.Rows[0]["x"])
	require.Equal(t, "beta", res.Rows[1]["x"])
	for _, row := range res.Rows {
		require.Equal(t, "literal", row["tag"])
		require.Equal(t, false, row["flag"])
		require.Contains(t, row, "missing")
		require.Nil(t, row["missing"])
	}
}

func TestExecute_WithLiteralProjectionAlias(t *testing.T) {
	res := executeLiteralProjection(t, `MATCH (b:backlog_item) WITH "literal" AS tag, b.id AS id RETURN tag, id ORDER BY id LIMIT 1;`)
	require.Len(t, res.Rows, 1)
	require.Equal(t, "literal", res.Rows[0]["tag"])
	require.Equal(t, "BLI-LIT-1", res.Rows[0]["id"])
}
