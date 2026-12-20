package query

import (
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// CLI/parser boundaries for UNION of MATCH RETURN arms
// (BLI-1797661253480748000-52baecd4 / PRI-1797661276741195000-655da632).

func TestExtractTargetKinds_UnionIncludesBothArmKinds(t *testing.T) {
	ast, err := traversal.ParseZPARQL(`MATCH (g:goal) RETURN g.id AS id UNION MATCH (r:requirement) RETURN r.id AS id;`)
	require.NoError(t, err)
	require.Equal(t, []string{"goal", "requirement"}, extractTargetKinds(ast))
}

func TestParseZPARQL_UnionAllRejected(t *testing.T) {
	_, err := traversal.ParseZPARQL(`MATCH (g:goal) RETURN g.id AS id UNION ALL MATCH (r:requirement) RETURN r.id AS id;`)
	require.Error(t, err)
}
