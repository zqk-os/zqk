package traversal_test

import (
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// Boundary coverage for UNWIND then MATCH
// (BLI-1797708672324834000-c670ca2e / PRI-1797708678707351000-74c12934).

func parseUnwindMatchExpectError(t *testing.T, query string) {
	t.Helper()
	_, err := traversal.ParseZPARQL(query)
	require.Error(t, err)
}

func TestParseZPARQL_UnwindThenMatchBoundaries(t *testing.T) {
	t.Run("unwind then garbage rejected", func(t *testing.T) {
		parseUnwindMatchExpectError(t, `UNWIND ["alpha"] AS x GARBAGE;`)
	})
	t.Run("non list rejected", func(t *testing.T) {
		parseUnwindMatchExpectError(t, `UNWIND "alpha" AS x MATCH (n:goal) RETURN x;`)
	})
	t.Run("empty list rejected", func(t *testing.T) {
		parseUnwindMatchExpectError(t, `UNWIND [] AS x MATCH (n:goal) RETURN x;`)
	})
	t.Run("missing AS rejected", func(t *testing.T) {
		parseUnwindMatchExpectError(t, `UNWIND ["alpha"] MATCH (n:goal) RETURN x;`)
	})
	t.Run("unwind then match then unwind out of scope", func(t *testing.T) {
		parseUnwindMatchExpectError(t, `UNWIND ["alpha"] AS x MATCH (n:goal) UNWIND ["beta"] AS y RETURN x, y;`)
	})
	t.Run("collected match list remains out of scope", func(t *testing.T) {
		parseUnwindMatchExpectError(t, `UNWIND g.id AS x MATCH (n:goal) RETURN x;`)
	})
	t.Run("coalesce remains out of scope", func(t *testing.T) {
		parseUnwindMatchExpectError(t, `MATCH (n) RETURN coalesce(n.note, "none");`)
	})
	t.Run("is not empty remains out of scope", func(t *testing.T) {
		parseUnwindMatchExpectError(t, `MATCH (n) WHERE n.note IS NOT EMPTY RETURN n.id;`)
	})
}
