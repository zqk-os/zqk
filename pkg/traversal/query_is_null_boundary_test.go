package traversal_test

import (
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// IS NULL must keep explicit null property values
// (BLI-1797685771552820000-0575503c / PRI-1797685791717145000-6698d8a0).

func TestExecute_IsNullKeepsExplicitNullProperty(t *testing.T) {
	idx := traversal.NewGraphIndex()
	idx.AddNode("GOAL-NULL-N", "goal", map[string]any{"id": "GOAL-NULL-N", "note": nil})
	idx.AddNode("GOAL-NULL-P", "goal", map[string]any{"id": "GOAL-NULL-P", "note": "present"})

	rows := executeIsNull(t, idx, `MATCH (n:goal) WHERE n.note IS NULL RETURN n.id;`)
	require.Len(t, rows, 1)
	require.Equal(t, "GOAL-NULL-N", rows[0]["n.id"])
}
