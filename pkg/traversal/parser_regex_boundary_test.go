package traversal_test

import (
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// Boundary coverage for regex predicates
// (BLI-1797700639212623000-0966dc48 / PRI-1797700645684726000-700dd396).

func TestParseZPARQL_RegexBoundaries(t *testing.T) {
	t.Run("non string pattern rejected", func(t *testing.T) {
		_, err := traversal.ParseZPARQL(`MATCH (n) WHERE n.id =~ 1 RETURN n.id;`)
		require.Error(t, err)
	})
	t.Run("where variable comparison remains out of scope", func(t *testing.T) {
		_, err := traversal.ParseZPARQL(`UNWIND ["GOAL-1"] AS x MATCH (n:goal) WHERE n.id = x RETURN n.id;`)
		require.Error(t, err)
	})
}
