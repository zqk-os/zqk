package query

import (
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// CLI/parser boundaries for SKIP as an OFFSET alias
// (BLI-1797646314107805000-50e25163 / PRI-1797646331515849000-d16cce93).

func TestParseZPARQL_SkipAliasKeepsOffsetAndRejectsNegativeSkip(t *testing.T) {
	ast, err := traversal.ParseZPARQL(`MATCH (b:backlog_item) RETURN b.id LIMIT 2 SKIP 1;`)
	require.NoError(t, err)
	require.Equal(t, 2, ast.Limit)
	require.Equal(t, 1, ast.Offset)

	_, err = traversal.ParseZPARQL(`MATCH (b:backlog_item) RETURN b.id SKIP -1;`)
	require.Error(t, err)
}
