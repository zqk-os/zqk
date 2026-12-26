package traversal_test

import (
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// Boundary coverage for CONTAINS fail-closed operands
// (BLI-1797686103232527000-0ccd338d / PRI-1797686119591797000-d2bd8a57).

func TestParseZPARQL_ContainsBoundaries(t *testing.T) {
	t.Run("non string substring rejected", func(t *testing.T) {
		_, err := traversal.ParseZPARQL(`MATCH (n) WHERE n.id CONTAINS 1 RETURN n.id;`)
		require.Error(t, err)
	})
	t.Run("where variable comparison remains out of scope", func(t *testing.T) {
		_, err := traversal.ParseZPARQL(`UNWIND ["GOAL-1"] AS x MATCH (n:goal) WHERE n.id = x RETURN n.id;`)
		require.Error(t, err)
	})
}
