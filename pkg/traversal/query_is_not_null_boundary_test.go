package traversal_test

import (
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// IS NOT NULL must drop explicit null property values
// (BLI-1797692721372756000-179a1431 / PRI-1797692735741844000-15522d6c).

func TestExecute_IsNotNullDropsExplicitNullProperty(t *testing.T) {
	idx := traversal.NewGraphIndex()
	idx.AddNode("GOAL-NOTNULL-N", "goal", map[string]any{"id": "GOAL-NOTNULL-N", "note": nil})
	idx.AddNode("GOAL-NOTNULL-P", "goal", map[string]any{"id": "GOAL-NOTNULL-P", "note": "present"})

	rows := executeIsNotNull(t, idx, `MATCH (n:goal) WHERE n.note IS NOT NULL RETURN n.id;`)
	require.Len(t, rows, 1)
	require.Equal(t, "GOAL-NOTNULL-P", rows[0]["n.id"])
}
