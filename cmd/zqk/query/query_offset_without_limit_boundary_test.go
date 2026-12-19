package query

import (
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// CLI parse boundary for OFFSET without LIMIT
// (BLI-1797638054784060000-ec5471b7 / PRI-1797638138561621000-5c282ab8).

func TestParseZPARQL_CLIOffsetWithoutLimitBoundaries(t *testing.T) {
	ast, err := traversal.ParseZPARQL(`MATCH (b:backlog_item) RETURN b.id OFFSET 0;`)
	require.NoError(t, err)
	require.Equal(t, 0, ast.Limit)
	require.Equal(t, 0, ast.Offset)

	_, err = traversal.ParseZPARQL(`MATCH (b:backlog_item) RETURN b.id OFFSET -3;`)
	require.Error(t, err)
}
