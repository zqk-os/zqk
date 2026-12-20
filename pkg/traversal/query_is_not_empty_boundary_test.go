package traversal_test

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// IS NOT EMPTY must drop missing, null, and empty properties
// (BLI-1797716527147603000-94fca3ee / PRI-1797716533384704000-2b99089a).

func TestExecute_IsNotEmptyDropsMissingEmptyAndNull(t *testing.T) {
	idx := isNotEmptyIndex()
	idx.AddNode("GOAL-NONEMPTY-4", "goal", map[string]any{"id": "GOAL-NONEMPTY-4", "note": nil})
	rows := executeIsNotEmpty(t, idx, `MATCH (n) WHERE n.note IS NOT EMPTY RETURN n.id;`)
	require.Len(t, rows, 1)
	require.Equal(t, "GOAL-NONEMPTY-3", rows[0]["n.id"])
}

func TestExecute_IsNotEmptyKeepsNonEmptyList(t *testing.T) {
	idx := isNotEmptyIndex()
	idx.AddNode("GOAL-NONEMPTY-5", "goal", map[string]any{"id": "GOAL-NONEMPTY-5", "note": []any{"a"}})
	idx.AddNode("GOAL-NONEMPTY-6", "goal", map[string]any{"id": "GOAL-NONEMPTY-6", "note": []any{}})
	rows := executeIsNotEmpty(t, idx, `MATCH (n) WHERE n.id = "GOAL-NONEMPTY-5" AND n.note IS NOT EMPTY RETURN n.id;`)
	require.Len(t, rows, 1)
	emptyRows := executeIsNotEmpty(t, idx, `MATCH (n) WHERE n.id = "GOAL-NONEMPTY-6" AND n.note IS NOT EMPTY RETURN n.id;`)
	require.Empty(t, emptyRows)
}
