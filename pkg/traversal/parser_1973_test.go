package traversal

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestParseZPARQL_RejectsTrailingTokensAndNonPositiveLimit_Issue1973(t *testing.T) {
	invalid := []string{
		"MATCH (b:backlog_item) RETURN b.id GARBAGE;",
		"MATCH (b:backlog_item) RETURN b.id WHERE b.status = 'open'",
		"MATCH (b:backlog_item) RETURN b.id SKIP 1",
		"MATCH (b:backlog_item) RETURN b.id LIMIT 5 ORDER BY b.id",
		"MATCH (b:backlog_item) RETURN b.id MATCH (g:goal) RETURN g.id",
		"MATCH (b:backlog_item) RETURN b.id LIMIT 0",
		"MATCH (b:backlog_item) RETURN b.id LIMIT -1",
	}
	for _, q := range invalid {
		_, err := ParseZPARQL(q)
		require.Error(t, err, "expected syntax error for %q", q)
	}

	// Valid query with LIMIT >= 1 and optional trailing semicolon still parses cleanly.
	ast, err := ParseZPARQL("MATCH (b:backlog_item) RETURN b.id LIMIT 5;")
	require.NoError(t, err)
	require.Equal(t, 5, ast.Limit)
}
