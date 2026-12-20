package traversal_test

import (
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// Boundary coverage for IS NOT NULL predicates
// (BLI-1797692721372756000-179a1431 / PRI-1797692735741844000-15522d6c).

func TestParseZPARQL_IsNotNullBoundaries(t *testing.T) {
	t.Run("is not without null rejected", func(t *testing.T) {
		_, err := traversal.ParseZPARQL(`MATCH (n) WHERE n.note IS NOT RETURN n.id;`)
		require.Error(t, err)
	})
	t.Run("where variable comparison remains out of scope", func(t *testing.T) {
		_, err := traversal.ParseZPARQL(`UNWIND ["GOAL-1"] AS x MATCH (n:goal) WHERE n.id = x RETURN n.id;`)
		require.Error(t, err)
	})
}
