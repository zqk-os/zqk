package traversal_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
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

// XOR with an unknown operand is unknown, so neither XOR nor NOT (... XOR ...)
// may keep a row whose optional right-hand variable is unmatched.
func TestExecute_XorWithUnmatchedOptionalRightHandExcludesRow(t *testing.T) {
	idx := traversal.NewGraphIndex()
	idx.AddNode("GOAL-OPT", "goal", map[string]any{"id": "GOAL-OPT", "parent_ref": "MISSING"})

	queries := []string{
		`MATCH (g:goal) OPTIONAL MATCH (g)-[:parent_ref]->(p:goal) WHERE g.id = "GOAL-OPT" XOR g.parent_ref = p RETURN g.id;`,
		`MATCH (g:goal) OPTIONAL MATCH (g)-[:parent_ref]->(p:goal) WHERE g.id = "NO-SUCH" XOR g.parent_ref = p RETURN g.id;`,
		`MATCH (g:goal) OPTIONAL MATCH (g)-[:parent_ref]->(p:goal) WHERE NOT (g.id = "GOAL-OPT" XOR g.parent_ref = p) RETURN g.id;`,
	}
	for _, query := range queries {
		ast, err := traversal.ParseZPARQL(query)
		require.NoError(t, err, query)
		res, err := traversal.NewQueryExecutor(idx).Execute(context.Background(), ast)
		require.NoError(t, err, query)
		require.Empty(t, res.Rows, query)
	}
}
