package traversal_test

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// XOR must drop rows where both combined predicates agree
// (BLI-1797700665877401000-58509cf1 / PRI-1797700671895504000-d6ad2fe9).

func TestExecute_XorDropsBothTrueAndBothFalse(t *testing.T) {
	rows := executeXor(t, xorIndex(), `MATCH (n) WHERE n.status = "complete" XOR n.note = "x" RETURN n.id;`)
	require.Len(t, rows, 2)
	for _, row := range rows {
		require.NotEqual(t, "GOAL-XOR-1", row["n.id"])
	}
}

func TestExecute_XorDropsBothFalsePredicates(t *testing.T) {
	rows := executeXor(t, xorIndex(), `MATCH (n) WHERE n.status = "missing" XOR n.note = "z" RETURN n.id;`)
	require.Empty(t, rows)
}
