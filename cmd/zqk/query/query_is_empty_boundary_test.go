package query

import (
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// CLI/parser boundaries for IS EMPTY predicates
// (BLI-1797700691916787000-06e3f0ea / PRI-1797700698577800000-41b41c6f).

func TestParseZPARQL_IsEmptyCLIBoundaries(t *testing.T) {
	t.Run("where variable comparison remains out of scope", func(t *testing.T) {
		_, err := traversal.ParseZPARQL(`UNWIND ["GOAL-1"] AS x MATCH (n:goal) WHERE n.id = x RETURN n.id;`)
		require.Error(t, err)
	})
	t.Run("is without empty or null rejected", func(t *testing.T) {
		_, err := traversal.ParseZPARQL(`MATCH (n) WHERE n.note IS RETURN n.id;`)
		require.Error(t, err)
	})
}
