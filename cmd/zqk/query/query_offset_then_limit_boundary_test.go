package query

import (
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// CLI/parser boundaries for OFFSET before LIMIT
// (BLI-1797646427288302000-111114a6 / PRI-1797646447143822000-9b67dcab).

func TestParseZPARQL_OffsetThenLimitKeepsPageAndRejectsBadLimit(t *testing.T) {
	ast, err := traversal.ParseZPARQL(`MATCH (b:backlog_item) RETURN b.id OFFSET 1 LIMIT 2;`)
	require.NoError(t, err)
	require.Equal(t, 2, ast.Limit)
	require.Equal(t, 1, ast.Offset)

	_, err = traversal.ParseZPARQL(`MATCH (b:backlog_item) RETURN b.id OFFSET 1 LIMIT 0;`)
	require.Error(t, err)
}
