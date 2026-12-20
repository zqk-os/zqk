package traversal_test

import (
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// Boundary coverage for CASE WHEN projections
// (BLI-1797677193229944000-b651bb03 / PRI-1797677231561323000-22e61ef6).

func TestParseZPARQL_CaseBoundaries(t *testing.T) {
	t.Run("missing WHEN rejected", func(t *testing.T) {
		_, err := traversal.ParseZPARQL(`MATCH (n) RETURN CASE n.id THEN "goal" END AS kind;`)
		require.Error(t, err)
	})
	t.Run("missing THEN rejected", func(t *testing.T) {
		_, err := traversal.ParseZPARQL(`MATCH (n) RETURN CASE WHEN n.id STARTS WITH "GOAL" "goal" END AS kind;`)
		require.Error(t, err)
	})
	t.Run("missing END rejected", func(t *testing.T) {
		_, err := traversal.ParseZPARQL(`MATCH (n) RETURN CASE WHEN n.id STARTS WITH "GOAL" THEN "goal" AS kind;`)
		require.Error(t, err)
	})
	t.Run("nested CASE remains out of scope", func(t *testing.T) {
		_, err := traversal.ParseZPARQL(`MATCH (n) RETURN CASE WHEN n.id STARTS WITH "GOAL" THEN CASE WHEN n.id STARTS WITH "G" THEN "g" END END AS kind;`)
		require.Error(t, err)
	})
}
