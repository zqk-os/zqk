package query

import (
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// CLI/parser boundaries for WITH between MATCH and RETURN
// (BLI-1797646543036465000-d9d2f168 / PRI-1797646562034526000-b93e9d54).

func TestParseZPARQL_WithClauseKeepsAliasAndRejectsUnbound(t *testing.T) {
	ast, err := traversal.ParseZPARQL(`MATCH (b:backlog_item) WITH b.id AS id RETURN id;`)
	require.NoError(t, err)
	require.Len(t, ast.With, 1)
	require.Equal(t, "id", ast.With[0].Alias)

	_, err = traversal.ParseZPARQL(`MATCH (b:backlog_item) WITH missing RETURN missing;`)
	require.Error(t, err)
}
