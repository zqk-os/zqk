package query

import (
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// CLI/parser boundaries for OPTIONAL MATCH after MATCH
// (BLI-1797653563134177000-5bee3237 / PRI-1797653638858184000-be8f09d7).

func TestExtractExplicitKinds_OptionalMatchIncludesOptionalKind(t *testing.T) {
	ast, err := traversal.ParseZPARQL(`MATCH (g:goal) OPTIONAL MATCH (g)-[:goal_refs]->(r:requirement) RETURN g.id, r.id;`)
	require.NoError(t, err)
	require.Equal(t, []string{"goal", "requirement"}, extractExplicitKinds(ast))
}

func TestExtractTargetKinds_OptionalMatchTypedHopsKeepExplicitKinds(t *testing.T) {
	ast, err := traversal.ParseZPARQL(`MATCH (g:goal) OPTIONAL MATCH (g:goal)-[:goal_refs]->(r:requirement) RETURN g.id, r.id;`)
	require.NoError(t, err)
	require.Equal(t, []string{"goal", "requirement"}, extractTargetKinds(ast))
}

func TestParseZPARQL_OptionalMatchRejectsQueryStart(t *testing.T) {
	_, err := traversal.ParseZPARQL(`OPTIONAL MATCH (g:goal) RETURN g.id;`)
	require.Error(t, err)
}
