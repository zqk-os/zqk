package traversal_test

import (
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// Boundary coverage for coalesce projections
// (BLI-1797712467169640000-e9e6cb07 / PRI-1797712476914221000-1b53c240).

func parseCoalesceExpectError(t *testing.T, query string) {
	t.Helper()
	_, err := traversal.ParseZPARQL(query)
	require.Error(t, err)
}

func TestParseZPARQL_CoalesceBoundaries(t *testing.T) {
	t.Run("empty argument list rejected", func(t *testing.T) {
		parseCoalesceExpectError(t, `MATCH (n) RETURN coalesce();`)
	})
	t.Run("missing closing paren rejected", func(t *testing.T) {
		parseCoalesceExpectError(t, `MATCH (n) RETURN coalesce(n.note, "none";`)
	})
	t.Run("nested functions out of scope", func(t *testing.T) {
		parseCoalesceExpectError(t, `MATCH (n) RETURN coalesce(coalesce(n.note, "none"), "fallback");`)
	})
	t.Run("unbound variable rejected", func(t *testing.T) {
		parseCoalesceExpectError(t, `MATCH (n) RETURN coalesce(m.note, "none");`)
	})
	t.Run("where variable comparison remains out of scope", func(t *testing.T) {
		parseCoalesceExpectError(t, `UNWIND ["GOAL-1"] AS x MATCH (n:goal) WHERE n.id = x RETURN n.id;`)
	})
}
