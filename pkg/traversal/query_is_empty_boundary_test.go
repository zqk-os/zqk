package traversal_test

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// IS EMPTY must keep explicit null and drop present non-empty values
// (BLI-1797700691916787000-06e3f0ea / PRI-1797700698577800000-41b41c6f).

func TestExecute_IsEmptyKeepsExplicitNullProperty(t *testing.T) {
	idx := isEmptyIndex()
	idx.AddNode("GOAL-EMPTY-N", "goal", map[string]any{"id": "GOAL-EMPTY-N", "note": nil})
	rows := executeIsEmpty(t, idx, `MATCH (n:goal) WHERE n.note IS EMPTY RETURN n.id;`)
	got := map[string]bool{}
	for _, row := range rows {
		got[row["n.id"].(string)] = true
	}
	require.True(t, got["GOAL-EMPTY-N"])
	require.False(t, got["GOAL-EMPTY-3"])
}

func TestExecute_IsEmptyDropsPresentNonEmptyProperty(t *testing.T) {
	rows := executeIsEmpty(t, isEmptyIndex(), `MATCH (n) WHERE n.note IS EMPTY RETURN n.id;`)
	for _, row := range rows {
		require.NotEqual(t, "GOAL-EMPTY-3", row["n.id"])
	}
}
