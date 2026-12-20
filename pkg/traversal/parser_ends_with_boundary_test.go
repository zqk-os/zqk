package traversal_test

import (
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// Boundary coverage for ENDS WITH predicates
// (BLI-1797677392806691000-5873a3b0 / PRI-1797677409661756000-3be799f6).

func TestParseZPARQL_EndsWithBoundaries(t *testing.T) {
	t.Run("ends without with rejected", func(t *testing.T) {
		_, err := traversal.ParseZPARQL(`MATCH (n) WHERE n.id ENDS "1" RETURN n.id;`)
		require.Error(t, err)
	})
	t.Run("non string suffix rejected", func(t *testing.T) {
		_, err := traversal.ParseZPARQL(`MATCH (n) WHERE n.id ENDS WITH 1 RETURN n.id;`)
		require.Error(t, err)
	})
	t.Run("where variable comparison remains out of scope", func(t *testing.T) {
		_, err := traversal.ParseZPARQL(`UNWIND ["GOAL-1"] AS x MATCH (n:goal) WHERE n.id = x RETURN n.id;`)
		require.Error(t, err)
	})
}
