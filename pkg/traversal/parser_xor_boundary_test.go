package traversal_test

import (
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// Boundary coverage for XOR predicates
// (BLI-1797700665877401000-58509cf1 / PRI-1797700671895504000-d6ad2fe9).

func TestParseZPARQL_XorBoundaries(t *testing.T) {
	t.Run("trailing xor rejected", func(t *testing.T) {
		_, err := traversal.ParseZPARQL(`MATCH (n) WHERE n.status = "complete" XOR RETURN n.id;`)
		require.Error(t, err)
	})
	t.Run("where variable comparison remains out of scope", func(t *testing.T) {
		_, err := traversal.ParseZPARQL(`UNWIND ["GOAL-1"] AS x MATCH (n:goal) WHERE n.id = x RETURN n.id;`)
		require.Error(t, err)
	})
}
