package traversal_test

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// coalesce must skip missing properties and keep empty strings
// (BLI-1797712467169640000-e9e6cb07 / PRI-1797712476914221000-1b53c240).

func TestExecute_CoalesceFallsThroughMissingProperty(t *testing.T) {
	rows := executeCoalesce(t, coalesceIndex(), `MATCH (g:goal) WHERE g.id = "GOAL-CO-2" RETURN coalesce(g.note, g.id) AS value;`)
	require.Len(t, rows, 1)
	require.Equal(t, "GOAL-CO-2", rows[0]["value"])
}

func TestExecute_CoalesceKeepsEmptyString(t *testing.T) {
	idx := coalesceIndex()
	idx.AddNode("GOAL-CO-3", "goal", map[string]any{"id": "GOAL-CO-3", "note": ""})
	rows := executeCoalesce(t, idx, `MATCH (g:goal) WHERE g.id = "GOAL-CO-3" RETURN coalesce(g.note, "none") AS note;`)
	require.Len(t, rows, 1)
	require.Equal(t, "", rows[0]["note"])
}

func TestExecute_CoalesceAllNullYieldsNull(t *testing.T) {
	rows := executeCoalesce(t, coalesceIndex(), `MATCH (g:goal) WHERE g.id = "GOAL-CO-2" RETURN coalesce(g.note, g.missing) AS value;`)
	require.Len(t, rows, 1)
	require.Nil(t, rows[0]["value"])
}
