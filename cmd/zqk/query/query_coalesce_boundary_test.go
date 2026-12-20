package query

import (
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// CLI/parser boundaries for coalesce projections
// (BLI-1797712467169640000-e9e6cb07 / PRI-1797712476914221000-1b53c240).

func TestParseZPARQL_CoalesceEmptyArgsRejected(t *testing.T) {
	_, err := traversal.ParseZPARQL(`MATCH (g:goal) RETURN coalesce();`)
	require.Error(t, err)
}

func TestParseZPARQL_CoalesceNestedRejected(t *testing.T) {
	_, err := traversal.ParseZPARQL(`MATCH (g:goal) RETURN coalesce(coalesce(g.note, "none"), "fallback");`)
	require.Error(t, err)
}
