package traversal_test

import (
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// Boundary coverage for IS NOT EMPTY predicates
// (BLI-1797716527147603000-94fca3ee / PRI-1797716533384704000-2b99089a).

func parseIsNotEmptyExpectError(t *testing.T, query string) {
	t.Helper()
	_, err := traversal.ParseZPARQL(query)
	require.Error(t, err)
}

func TestParseZPARQL_IsNotEmptyBoundaries(t *testing.T) {
	t.Run("is not without empty rejected", func(t *testing.T) {
		parseIsNotEmptyExpectError(t, `MATCH (n) WHERE n.note IS NOT RETURN n.id;`)
	})
	t.Run("is empty extra token rejected", func(t *testing.T) {
		parseIsNotEmptyExpectError(t, `MATCH (n) WHERE n.note IS NOT EMPTY EXTRA RETURN n.id;`)
	})
	t.Run("where variable comparison remains out of scope", func(t *testing.T) {
		parseIsNotEmptyExpectError(t, `UNWIND ["GOAL-NONEMPTY-3"] AS x MATCH (n:goal) WHERE n.id = x RETURN n.id;`)
	})
}
