package traversal_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// Unbound right-hand variables in WHERE must fail closed
// (REQ-1797735975896793000-6785ccfd / CRIT-1797735976737426000-ba3345c1).

func TestParseZPARQL_WhereUnboundRightHandVariableFailsClosed(t *testing.T) {
	_, err := traversal.ParseZPARQL(`MATCH (g:goal) WHERE g.id = x RETURN g.id;`)
	require.Error(t, err)
	require.Contains(t, err.Error(), "x")
	require.Contains(t, err.Error(), "never bound")
}

func TestParseZPARQL_WhereUnboundRightHandPropertyFailsClosed(t *testing.T) {
	_, err := traversal.ParseZPARQL(`MATCH (g:goal) WHERE g.id = missing.id RETURN g.id;`)
	require.Error(t, err)
	require.Contains(t, err.Error(), "missing")
	require.Contains(t, err.Error(), "never bound")
}

func TestParseZPARQL_WhereUnboundReferenceInsideLogicalExprFailsClosed(t *testing.T) {
	_, err := traversal.ParseZPARQL(`MATCH (g:goal) WHERE g.id = "GOAL-A" OR NOT (g.title = ghost) RETURN g.id;`)
	require.Error(t, err)
	require.Contains(t, err.Error(), "ghost")
}

func TestParseZPARQL_ProjectionComparisonStillRequiresLiteral(t *testing.T) {
	_, err := traversal.ParseZPARQL(`MATCH (g:goal) RETURN CASE WHEN g.id = g.title THEN "same" ELSE "diff" END;`)
	require.Error(t, err)
	require.Contains(t, err.Error(), "expected literal value")
}

func TestParseZPARQL_WhereInvalidRightHandTokenStillFails(t *testing.T) {
	_, err := traversal.ParseZPARQL(`MATCH (g:goal) WHERE g.id = ) RETURN g.id;`)
	require.Error(t, err)
	require.Contains(t, err.Error(), "expected literal value")
}

func TestExecute_WhereOptionalUnmatchedRightHandVariableExcludesRow(t *testing.T) {
	idx := traversal.NewGraphIndex()
	idx.AddNode("GOAL-OPT", "goal", map[string]any{"id": "GOAL-OPT", "parent_ref": "MISSING"})

	ast, err := traversal.ParseZPARQL(
		`MATCH (g:goal) OPTIONAL MATCH (g)-[:parent_ref]->(p:goal) WHERE g.parent_ref = p RETURN g.id;`)
	require.NoError(t, err)
	res, err := traversal.NewQueryExecutor(idx).Execute(context.Background(), ast)
	require.NoError(t, err)
	require.Empty(t, res.Rows)
}

func TestExecute_WhereNegatedUnmatchedOptionalRightHandExcludesRow(t *testing.T) {
	idx := traversal.NewGraphIndex()
	idx.AddNode("GOAL-OPT", "goal", map[string]any{"id": "GOAL-OPT", "parent_ref": "MISSING"})
	idx.AddNode("GOAL-B", "goal", map[string]any{"id": "GOAL-B", "title": "other"})

	queries := []string{
		`MATCH (g:goal) OPTIONAL MATCH (g)-[:parent_ref]->(p:goal) WHERE NOT (g.parent_ref = p) RETURN g.id;`,
		`MATCH (g:goal) OPTIONAL MATCH (g)-[:parent_ref]->(p:goal) WHERE NOT (NOT (g.parent_ref = p)) RETURN g.id;`,
		`MATCH (g:goal) OPTIONAL MATCH (g)-[:parent_ref]->(p:goal) WHERE g.parent_ref != p RETURN g.id;`,
		`MATCH (g:goal) OPTIONAL MATCH (g)-[:parent_ref]->(p:goal) WHERE g.id = "NO-SUCH" OR NOT (g.parent_ref = p) RETURN g.id;`,
		`MATCH (g:goal) OPTIONAL MATCH (g)-[:parent_ref]->(p:goal) WHERE g.id = g.id AND NOT (g.parent_ref = p) RETURN g.id;`,
	}
	for _, query := range queries {
		ast, err := traversal.ParseZPARQL(query)
		require.NoError(t, err, query)
		res, err := traversal.NewQueryExecutor(idx).Execute(context.Background(), ast)
		require.NoError(t, err, query)
		require.Empty(t, res.Rows, query)
	}
}

func TestExecute_WhereOrKeepsTrueBranchWhenOptionalRightHandIsUnmatched(t *testing.T) {
	idx := traversal.NewGraphIndex()
	idx.AddNode("GOAL-OPT", "goal", map[string]any{"id": "GOAL-OPT", "parent_ref": "MISSING"})

	ast, err := traversal.ParseZPARQL(
		`MATCH (g:goal) OPTIONAL MATCH (g)-[:parent_ref]->(p:goal) WHERE g.id = "GOAL-OPT" OR g.parent_ref = p RETURN g.id;`)
	require.NoError(t, err)
	res, err := traversal.NewQueryExecutor(idx).Execute(context.Background(), ast)
	require.NoError(t, err)
	require.Len(t, res.Rows, 1)
	require.Equal(t, "GOAL-OPT", res.Rows[0]["g.id"])
}

func TestExecute_WhereInequalityAgainstProperty(t *testing.T) {
	idx := traversal.NewGraphIndex()
	idx.AddNode("BLI-SAME", "backlog_item", map[string]any{"id": "BLI-SAME", "priority_plan_ref": "BLI-SAME"})
	idx.AddNode("BLI-DIFF", "backlog_item", map[string]any{"id": "BLI-DIFF", "priority_plan_ref": "PRI-OTHER"})

	ast, err := traversal.ParseZPARQL(`MATCH (b:backlog_item) WHERE b.id != b.priority_plan_ref RETURN b.id;`)
	require.NoError(t, err)
	res, err := traversal.NewQueryExecutor(idx).Execute(context.Background(), ast)
	require.NoError(t, err)
	require.Len(t, res.Rows, 1)
	require.Equal(t, "BLI-DIFF", res.Rows[0]["b.id"])
}

func TestParseZPARQL_UnionArmUnboundRightHandVariableFailsClosed(t *testing.T) {
	_, err := traversal.ParseZPARQL(
		`MATCH (g:goal) RETURN g.id UNION MATCH (b:backlog_item) WHERE b.id = g RETURN b.id;`)
	require.Error(t, err)
	require.Contains(t, err.Error(), "never bound")
}
