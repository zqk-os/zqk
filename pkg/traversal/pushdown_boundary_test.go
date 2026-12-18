package traversal_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// Boundary & negative proofs for REQ-1797593394471942002-b8efee98 /
// CRIT-1797593394471943000-61fb50fa: property predicate pushdown into
// KindScan/IndexSeek seeds must fail closed on non-equality/malformed input,
// preserve valid matches, and leave PushdownDone false when nothing is pushed.

func TestPushdownBoundary_EmptyFilterSetLeavesPushdownDoneFalse(t *testing.T) {
	idx := traversal.NewGraphIndex()
	idx.AddNode("T-1", "task", map[string]any{"status": "open"})
	planner := traversal.NewQueryPlanner(idx)

	plan, err := planner.Plan(traversal.QuerySpec{TargetKind: "task"})
	require.NoError(t, err)
	require.False(t, plan.PushdownDone, "empty FieldFilters must leave PushdownDone false")
	require.Equal(t, traversal.OpKindScan, plan.Root.Type)
	require.Empty(t, plan.Root.Filters)

	planID, err := planner.Plan(traversal.QuerySpec{StartID: "T-1"})
	require.NoError(t, err)
	require.False(t, planID.PushdownDone)
	require.True(t, planID.IndexSeekUsed)
	require.Empty(t, planID.Root.Filters)
}

func TestPushdownBoundary_KindScanCarriesEqualityFiltersAndDoesNotDropValidMatches(t *testing.T) {
	idx := traversal.NewGraphIndex()
	idx.AddNode("T-ACTIVE-1", "task", map[string]any{"status": "active", "tier": "P1"})
	idx.AddNode("T-ACTIVE-2", "task", map[string]any{"status": "active", "tier": "P2"})
	idx.AddNode("T-DONE", "task", map[string]any{"status": "done", "tier": "P1"})
	idx.AddNode("G-1", "goal", map[string]any{"status": "active"})

	planner := traversal.NewQueryPlanner(idx)
	plan, err := planner.Plan(traversal.QuerySpec{
		TargetKind:   "task",
		FieldFilters: map[string]any{"status": "active"},
	})
	require.NoError(t, err)
	require.True(t, plan.PushdownDone)
	require.Equal(t, traversal.OpKindScan, plan.Root.Type)
	require.Equal(t, map[string]any{"status": "active"}, plan.Root.Filters)

	kindIDs := idx.GetNodesByKind("task")
	matched := traversal.ApplyPushdownFilters(idx, kindIDs, plan.Root.Filters)
	require.ElementsMatch(t, []string{"T-ACTIVE-1", "T-ACTIVE-2"}, matched,
		"pushdown must keep every valid KindScan match and reject non-matching peers")

	exec := traversal.NewQueryExecutor(idx)
	ast, err := traversal.ParseZPARQL(
		`MATCH (t:task {status: "active"}) RETURN t.id AS id;`,
	)
	require.NoError(t, err)
	res, err := exec.Execute(context.Background(), ast)
	require.NoError(t, err)
	require.Len(t, res.Rows, 2)

	gotPlan := exec.LastPlan()
	require.NotNil(t, gotPlan)
	require.True(t, gotPlan.PushdownDone)
	require.Equal(t, traversal.OpProject, gotPlan.Root.Type)
	scan := traversal.PlanScanRoot(gotPlan)
	require.Equal(t, traversal.OpKindScan, scan.Type)
	require.Equal(t, map[string]any{"status": "active"}, scan.Filters)
}

func TestPushdownBoundary_IndexSeekStillWorksWithExtraPropertyFilters(t *testing.T) {
	idx := traversal.NewGraphIndex()
	idx.AddNode("BLI-OK", "backlog_item", map[string]any{"status": "planned", "priority_tier": "P1"})
	idx.AddNode("BLI-BAD", "backlog_item", map[string]any{"status": "done", "priority_tier": "P1"})

	planner := traversal.NewQueryPlanner(idx)
	plan, err := planner.Plan(traversal.QuerySpec{
		StartID: "BLI-OK",
		FieldFilters: map[string]any{
			"status": "planned",
		},
	})
	require.NoError(t, err)
	require.True(t, plan.IndexSeekUsed)
	require.True(t, plan.PushdownDone)
	require.Equal(t, traversal.OpIndexSeek, plan.Root.Type)
	require.Equal(t, map[string]any{"status": "planned"}, plan.Root.Filters)

	kept := traversal.ApplyPushdownFilters(idx, []string{"BLI-OK"}, plan.Root.Filters)
	require.Equal(t, []string{"BLI-OK"}, kept)

	rejected := traversal.ApplyPushdownFilters(idx, []string{"BLI-OK"}, map[string]any{"status": "done"})
	require.Empty(t, rejected, "IndexSeek seed must still honor pushed property equality filters")

	exec := traversal.NewQueryExecutor(idx)
	ast, err := traversal.ParseZPARQL(
		`MATCH (b:backlog_item {id: "BLI-OK", status: "planned"}) RETURN b.id AS id;`,
	)
	require.NoError(t, err)
	res, err := exec.Execute(context.Background(), ast)
	require.NoError(t, err)
	require.Len(t, res.Rows, 1)
	require.Equal(t, "BLI-OK", res.Rows[0]["id"])

	gotPlan := exec.LastPlan()
	require.NotNil(t, gotPlan)
	require.True(t, gotPlan.IndexSeekUsed)
	require.True(t, gotPlan.PushdownDone)
	require.Equal(t, traversal.OpProject, gotPlan.Root.Type)
	require.Equal(t, traversal.OpIndexSeek, traversal.PlanScanRoot(gotPlan).Type)
	require.Equal(t, "planned", traversal.PlanScanRoot(gotPlan).Filters["status"])

	miss, err := traversal.ParseZPARQL(
		`MATCH (b:backlog_item {id: "BLI-OK", status: "done"}) RETURN b.id AS id;`,
	)
	require.NoError(t, err)
	missRes, err := exec.Execute(context.Background(), miss)
	require.NoError(t, err)
	require.Empty(t, missRes.Rows, "id IndexSeek with conflicting property filter must yield no rows")
}

func TestPushdownBoundary_NonEqualityPredicatesNotPushedFailClosed(t *testing.T) {
	idx := traversal.NewGraphIndex()
	idx.AddNode("N-1", "task", map[string]any{"score": 10, "status": "active"})
	idx.AddNode("N-2", "task", map[string]any{"score": 3, "status": "active"})

	seedVar := "n"
	cases := []traversal.Expr{
		traversal.ComparisonExpr{
			Property: traversal.PropertyRef{Variable: seedVar, Field: "score"},
			Op:       traversal.OpGt,
			Value:    5,
		},
		traversal.ComparisonExpr{
			Property: traversal.PropertyRef{Variable: seedVar, Field: "status"},
			Op:       traversal.OpNotEq,
			Value:    "done",
		},
		traversal.ComparisonExpr{
			Property: traversal.PropertyRef{Variable: seedVar, Field: "status"},
			Op:       traversal.OpContains,
			Value:    "act",
		},
		traversal.ComparisonExpr{
			Property: traversal.PropertyRef{Variable: seedVar, Field: "score"},
			Op:       traversal.OpLt,
			Value:    100,
		},
	}

	for _, expr := range cases {
		pushed := traversal.ExtractEqualityPushdown(expr, seedVar)
		require.Empty(t, pushed, "non-equality predicate %#v must not push into KindScan/IndexSeek Filters", expr)
	}

	ast, err := traversal.ParseZPARQL(
		`MATCH (n:task) WHERE n.score > 5 RETURN n.id AS id;`,
	)
	require.NoError(t, err)

	planner := traversal.NewQueryPlanner(idx)
	plan, err := planner.PlanAST(ast)
	require.NoError(t, err)
	require.False(t, plan.PushdownDone,
		"non-equality WHERE must not mark PushdownDone; residual filterBindings remains the enforcement path")
	require.Equal(t, traversal.OpProject, plan.Root.Type)
	require.NotEmpty(t, plan.Root.Children)
	require.Equal(t, traversal.OpFilter, plan.Root.Children[0].Type)
	require.Equal(t, traversal.OpKindScan, traversal.PlanScanRoot(plan).Type)
	require.Empty(t, traversal.PlanScanRoot(plan).Filters)

	exec := traversal.NewQueryExecutor(idx)
	res, err := exec.Execute(context.Background(), ast)
	require.NoError(t, err)
	require.Len(t, res.Rows, 1)
	require.Equal(t, "N-1", res.Rows[0]["id"],
		"fail-closed pushdown must not drop valid residual WHERE matches")
}

func TestPushdownBoundary_MalformedPredicatesFailClosedSafely(t *testing.T) {
	require.Empty(t, traversal.ExtractEqualityPushdown(nil, "n"))
	require.Empty(t, traversal.ExtractEqualityPushdown(
		traversal.ComparisonExpr{
			Property: traversal.PropertyRef{Variable: "n", Field: ""},
			Op:       traversal.OpEq,
			Value:    "x",
		},
		"n",
	))
	require.Empty(t, traversal.ExtractEqualityPushdown(
		traversal.ComparisonExpr{
			Property: traversal.PropertyRef{Variable: "other", Field: "status"},
			Op:       traversal.OpEq,
			Value:    "active",
		},
		"n",
	))
	require.Empty(t, traversal.ExtractEqualityPushdown(
		traversal.LogicalExpr{Op: "XOR"},
		"n",
	), "unsupported logical ops must fail closed without panic")

	idx := traversal.NewGraphIndex()
	idx.AddNode("T-1", "task", map[string]any{"status": "active"})

	// ApplyPushdownFilters must tolerate nil/empty filters and missing nodes.
	require.Equal(t, []string{"T-1"}, traversal.ApplyPushdownFilters(idx, []string{"T-1"}, nil))
	require.Equal(t, []string{"T-1"}, traversal.ApplyPushdownFilters(idx, []string{"T-1"}, map[string]any{}))
	require.Empty(t, traversal.ApplyPushdownFilters(idx, []string{"MISSING"}, map[string]any{"status": "active"}))
	require.Empty(t, traversal.ApplyPushdownFilters(nil, []string{"T-1"}, map[string]any{"status": "active"}))

	planner := traversal.NewQueryPlanner(idx)
	plan, err := planner.PlanAST(&traversal.QueryAST{
		Patterns: []traversal.PathPattern{
			{Nodes: []traversal.NodePattern{{Variable: "n", Kind: "task"}}},
		},
		Where: traversal.ComparisonExpr{
			Property: traversal.PropertyRef{Variable: "n", Field: ""},
			Op:       traversal.OpEq,
			Value:    "active",
		},
		Returns: []traversal.ProjectionItem{{Variable: "n", Property: "id", Alias: "id"}},
	})
	require.NoError(t, err)
	require.False(t, plan.PushdownDone)
	require.Equal(t, traversal.OpProject, plan.Root.Type)
	require.Empty(t, traversal.PlanScanRoot(plan).Filters)
}

func TestPushdownBoundary_EqualityWHEREPushesIntoKindScanSeed(t *testing.T) {
	idx := traversal.NewGraphIndex()
	idx.AddNode("T-1", "task", map[string]any{"status": "active"})
	idx.AddNode("T-2", "task", map[string]any{"status": "done"})

	ast, err := traversal.ParseZPARQL(
		`MATCH (n:task) WHERE n.status = "active" RETURN n.id AS id;`,
	)
	require.NoError(t, err)

	planner := traversal.NewQueryPlanner(idx)
	plan, err := planner.PlanAST(ast)
	require.NoError(t, err)
	require.True(t, plan.PushdownDone)
	require.Equal(t, traversal.OpProject, plan.Root.Type)
	require.NotEmpty(t, plan.Root.Children)
	require.Equal(t, traversal.OpFilter, plan.Root.Children[0].Type)
	require.Equal(t, traversal.OpKindScan, traversal.PlanScanRoot(plan).Type)
	require.Equal(t, map[string]any{"status": "active"}, traversal.PlanScanRoot(plan).Filters)

	exec := traversal.NewQueryExecutor(idx)
	res, err := exec.Execute(context.Background(), ast)
	require.NoError(t, err)
	require.Len(t, res.Rows, 1)
	require.Equal(t, "T-1", res.Rows[0]["id"])
}
