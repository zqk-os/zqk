package traversal_test

import (
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// UNWIND then MATCH must yield no rows when MATCH finds nothing
// (BLI-1797708672324834000-c670ca2e / PRI-1797708678707351000-74c12934).

func TestExecute_UnwindThenMatchEmptyMatchYieldsNoRows(t *testing.T) {
	rows := executeUnwindMatch(t, unwindMatchIndex(), `UNWIND ["alpha"] AS x MATCH (n:goal) WHERE n.id = "MISSING" RETURN x, n.id;`)
	require.Empty(t, rows)
}

func TestExecute_UnwindThenMatchKeepsMatchFilter(t *testing.T) {
	rows := executeUnwindMatch(t, unwindMatchIndex(), `UNWIND ["alpha"] AS x MATCH (n:goal) WHERE n.id = "GOAL-UM-2" RETURN x, n.id;`)
	require.Len(t, rows, 1)
	require.Equal(t, "GOAL-UM-2", rows[0]["n.id"])
}

func TestExecute_UnwindThenMatchLimitKeepsPrefix(t *testing.T) {
	rows := executeUnwindMatch(t, unwindMatchIndex(), `UNWIND ["alpha", "beta"] AS x MATCH (n:goal) RETURN n.id, x LIMIT 3;`)
	require.Len(t, rows, 3)
}

func TestExecute_UnwindThenMatchMissingIndexYieldsNoRows(t *testing.T) {
	rows := executeUnwindMatch(t, traversal.NewGraphIndex(), `UNWIND ["alpha"] AS x MATCH (n:goal) RETURN x, n.id;`)
	require.Empty(t, rows)
}
