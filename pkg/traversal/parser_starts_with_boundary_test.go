package traversal_test

import (
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// Boundary coverage for STARTS WITH predicates
// (BLI-1797669018658985000-96a8f14c / PRI-1797669063203311000-d0990df0).

func TestParseZPARQL_StartsWithBoundaries(t *testing.T) {
	t.Run("starts without with rejected", func(t *testing.T) {
		_, err := traversal.ParseZPARQL(`MATCH (n) WHERE n.id STARTS "GOAL" RETURN n.id;`)
		require.Error(t, err)
	})
	t.Run("non string prefix rejected", func(t *testing.T) {
		_, err := traversal.ParseZPARQL(`MATCH (n) WHERE n.id STARTS WITH 1 RETURN n.id;`)
		require.Error(t, err)
	})
	t.Run("where variable comparison remains out of scope", func(t *testing.T) {
		_, err := traversal.ParseZPARQL(`UNWIND ["GOAL-1"] AS x MATCH (n:goal) WHERE n.id = x RETURN n.id;`)
		require.Error(t, err)
	})
}
