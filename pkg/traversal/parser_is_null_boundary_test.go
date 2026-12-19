package traversal_test

import (
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// Boundary coverage for IS NULL predicates
// (BLI-1797685771552820000-0575503c / PRI-1797685791717145000-6698d8a0).

func TestParseZPARQL_IsNullBoundaries(t *testing.T) {
	t.Run("is without null rejected", func(t *testing.T) {
		_, err := traversal.ParseZPARQL(`MATCH (n) WHERE n.note IS RETURN n.id;`)
		require.Error(t, err)
	})
	t.Run("is not null remains out of scope", func(t *testing.T) {
		_, err := traversal.ParseZPARQL(`MATCH (n) WHERE n.note IS NOT NULL RETURN n.id;`)
		require.Error(t, err)
	})
	t.Run("regex remains out of scope", func(t *testing.T) {
		_, err := traversal.ParseZPARQL(`MATCH (n) WHERE n.id =~ "GOAL.*" RETURN n.id;`)
		require.Error(t, err)
	})
}
