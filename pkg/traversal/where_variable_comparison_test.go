package traversal_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// WHERE comparisons must accept bound variables and properties on the right-hand side
// (REQ-1797735975896793000-6785ccfd / CRIT-1797735976737425000-794219cf).

func whereVariableIndex() *traversal.GraphIndex {
	idx := traversal.NewGraphIndex()
	idx.AddNode("BLI-SAME", "backlog_item", map[string]any{
		"id": "BLI-SAME", "priority_plan_ref": "BLI-SAME", "status": "open",
	})
	idx.AddNode("BLI-DIFF", "backlog_item", map[string]any{
		"id": "BLI-DIFF", "priority_plan_ref": "PRI-OTHER", "status": "open",
	})
	idx.AddNode("GOAL-A", "goal", map[string]any{"id": "GOAL-A", "title": "shared"})
	idx.AddNode("GOAL-B", "goal", map[string]any{"id": "GOAL-B", "title": "shared"})
	idx.AddNode("GOAL-C", "goal", map[string]any{"id": "GOAL-C", "title": "other"})
	return idx
}

func executeWhereQuery(t *testing.T, idx *traversal.GraphIndex, query string) *traversal.QueryResult {
	t.Helper()
	ast, err := traversal.ParseZPARQL(query)
	require.NoError(t, err)
	res, err := traversal.NewQueryExecutor(idx).Execute(context.Background(), ast)
	require.NoError(t, err)
	return res
}

func resultIDs(res *traversal.QueryResult, column string) []string {
	ids := make([]string, 0, len(res.Rows))
	for _, row := range res.Rows {
		id, _ := row[column].(string)
		ids = append(ids, id)
	}
	return ids
}

func TestExecute_WherePropertyEqualsProperty(t *testing.T) {
	res := executeWhereQuery(t, whereVariableIndex(),
		`MATCH (b:backlog_item) WHERE b.id = b.priority_plan_ref RETURN b.id ORDER BY b.id;`)
	require.Equal(t, []string{"BLI-SAME"}, resultIDs(res, "b.id"))
}

func TestExecute_WherePropertyEqualsBoundVariable(t *testing.T) {
	res := executeWhereQuery(t, whereVariableIndex(),
		`MATCH (b:backlog_item) WHERE b.id = b RETURN b.id ORDER BY b.id;`)
	require.ElementsMatch(t, []string{"BLI-SAME", "BLI-DIFF"}, resultIDs(res, "b.id"))
}

func TestExecute_WherePropertyEqualsOtherBoundVariable(t *testing.T) {
	res := executeWhereQuery(t, whereVariableIndex(),
		`MATCH (b:backlog_item), (g:goal) WHERE b.priority_plan_ref = g RETURN b.id, g.id ORDER BY b.id;`)
	require.Empty(t, res.Rows)

	idx := whereVariableIndex()
	idx.AddNode("BLI-GOAL", "backlog_item", map[string]any{
		"id": "BLI-GOAL", "priority_plan_ref": "GOAL-A",
	})
	res = executeWhereQuery(t, idx,
		`MATCH (b:backlog_item), (g:goal) WHERE b.priority_plan_ref = g RETURN b.id, g.id ORDER BY g.id;`)
	require.Equal(t, []string{"BLI-GOAL"}, resultIDs(res, "b.id"))
	require.Equal(t, []string{"GOAL-A"}, resultIDs(res, "g.id"))
}

func TestExecute_WherePropertiesOfDifferentVariables(t *testing.T) {
	res := executeWhereQuery(t, whereVariableIndex(),
		`MATCH (a:goal), (c:goal) WHERE a.title = c.title AND a.id != c.id RETURN a.id, c.id ORDER BY a.id;`)
	require.Equal(t, []string{"GOAL-A", "GOAL-B"}, resultIDs(res, "a.id"))
	require.Equal(t, []string{"GOAL-B", "GOAL-A"}, resultIDs(res, "c.id"))
}

func TestExecute_WhereLiteralComparisonPreserved(t *testing.T) {
	res := executeWhereQuery(t, whereVariableIndex(),
		`MATCH (b:backlog_item) WHERE b.id = "BLI-DIFF" AND b.status = 'open' RETURN b.id;`)
	require.Equal(t, []string{"BLI-DIFF"}, resultIDs(res, "b.id"))

	res = executeWhereQuery(t, whereVariableIndex(),
		`MATCH (b:backlog_item) WHERE b.status IN ["open"] RETURN b.id ORDER BY b.id;`)
	require.ElementsMatch(t, []string{"BLI-SAME", "BLI-DIFF"}, resultIDs(res, "b.id"))
}

func TestParseZPARQL_WhereRecordsRightHandReference(t *testing.T) {
	ast, err := traversal.ParseZPARQL(`MATCH (b:backlog_item) WHERE b.id = b.priority_plan_ref RETURN b.id;`)
	require.NoError(t, err)
	cmp, ok := ast.Where.(traversal.ComparisonExpr)
	require.True(t, ok)
	require.NotNil(t, cmp.RightRef)
	require.Equal(t, "b", cmp.RightRef.Variable)
	require.Equal(t, "priority_plan_ref", cmp.RightRef.Field)
	require.Nil(t, traversal.ExtractEqualityPushdown(ast.Where, "b"))
}
