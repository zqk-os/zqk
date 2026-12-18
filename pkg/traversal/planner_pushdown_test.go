package traversal_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// Satisfies REQ-1797593394471942002-b8efee98 / CRIT-1797593394471942000-dc49c699:
// Property equality predicates must be encoded on KindScan/IndexSeek and applied
// before EdgeExpand so rejected seeds never enter expansion.
func TestPushdown_KindScanEncodesPropertyFilters(t *testing.T) {
	idx := traversal.NewGraphIndex()
	idx.AddNode("BLI-1", "backlog_item", map[string]any{"status": "planned"})

	planner := traversal.NewQueryPlanner(idx)
	plan, err := planner.Plan(traversal.QuerySpec{
		TargetKind:   "backlog_item",
		FieldFilters: map[string]any{"status": "planned"},
	})
	require.NoError(t, err)
	require.NotNil(t, plan)
	require.True(t, plan.PushdownDone, "property filters must mark PushdownDone")
	require.Equal(t, traversal.OpKindScan, plan.Root.Type)
	require.Equal(t, "planned", plan.Root.Filters["status"])
	require.Contains(t, plan.Root.Predicate, "status")
}

func TestPushdown_PlanAST_InlinePropertyFiltersOnKindScan(t *testing.T) {
	idx := traversal.NewGraphIndex()
	idx.AddNode("BLI-1", "backlog_item", map[string]any{"status": "planned"})

	ast, err := traversal.ParseZPARQL(
		`MATCH (b:backlog_item {status: "planned"}) RETURN b.id;`,
	)
	require.NoError(t, err)

	planner := traversal.NewQueryPlanner(idx)
	plan, err := planner.PlanAST(ast)
	require.NoError(t, err)
	require.True(t, plan.PushdownDone)
	require.Equal(t, traversal.OpProject, plan.Root.Type)
	scan := traversal.PlanScanRoot(plan)
	require.Equal(t, traversal.OpKindScan, scan.Type)
	require.Equal(t, "planned", scan.Filters["status"])
}

func TestPushdown_PlanAST_WHEREEqualityPushedIntoKindScan(t *testing.T) {
	idx := traversal.NewGraphIndex()
	idx.AddNode("BLI-1", "backlog_item", map[string]any{"status": "active"})

	ast, err := traversal.ParseZPARQL(
		`MATCH (b:backlog_item)-[:criteria_refs]->(c:criteria) WHERE b.status = "active" RETURN b.id;`,
	)
	require.NoError(t, err)

	planner := traversal.NewQueryPlanner(idx)
	plan, err := planner.PlanAST(ast)
	require.NoError(t, err)
	require.True(t, plan.PushdownDone, "WHERE seed equality must push into KindScan")
	require.Equal(t, traversal.OpProject, plan.Root.Type)
	require.NotEmpty(t, plan.Root.Children)
	require.Equal(t, traversal.OpFilter, plan.Root.Children[0].Type, "residual WHERE still wraps Filter")
	scan := traversal.PlanScanRoot(plan)
	require.Equal(t, traversal.OpEdgeExpand, scan.Type)
	require.NotEmpty(t, scan.Children)
	seed := scan.Children[0]
	require.Equal(t, traversal.OpKindScan, seed.Type)
	require.Equal(t, "active", seed.Filters["status"])
}

func TestPushdown_IndexSeekEncodesResidualPropertyFilters(t *testing.T) {
	idx := traversal.NewGraphIndex()
	idx.AddNode("BLI-9", "backlog_item", map[string]any{"status": "planned"})

	planner := traversal.NewQueryPlanner(idx)
	plan, err := planner.Plan(traversal.QuerySpec{
		StartID:      "BLI-9",
		Relation:     "criteria_refs",
		FieldFilters: map[string]any{"status": "planned"},
	})
	require.NoError(t, err)
	require.True(t, plan.PushdownDone)
	require.Equal(t, traversal.OpEdgeExpand, plan.Root.Type)
	seek := plan.Root.Children[0]
	require.Equal(t, traversal.OpIndexSeek, seek.Type)
	require.Equal(t, "planned", seek.Filters["status"])
}

// Early-rejection proof: large kind cardinality N, filter selects K<<N; only K seeds
// enter EdgeExpand (non-matching never expanded).
func TestPushdown_EarlyRejectionBoundsEdgeExpand(t *testing.T) {
	idx := traversal.NewGraphIndex()
	const kindN = 400
	const matchK = 3

	for i := 0; i < kindN; i++ {
		status := "noise"
		id := fmt.Sprintf("BLI-%04d", i)
		if i < matchK {
			status = "needle"
			id = fmt.Sprintf("BLI-HIT-%d", i)
		}
		idx.AddNode(id, "backlog_item", map[string]any{"status": status, "title": id})
		critID := fmt.Sprintf("CRIT-%s", id)
		idx.AddNode(critID, "criteria", map[string]any{"title": critID})
		idx.AddEdge(id, "criteria_refs", critID)
	}

	ast, err := traversal.ParseZPARQL(
		`MATCH (b:backlog_item)-[:criteria_refs]->(c:criteria) WHERE b.status = "needle" RETURN b.id AS id;`,
	)
	require.NoError(t, err)

	exec := traversal.NewQueryExecutor(idx)
	res, err := exec.Execute(context.Background(), ast)
	require.NoError(t, err)
	require.Equal(t, matchK, res.Total, "result cardinality must equal pushed-filter matches")

	plan := exec.LastPlan()
	require.NotNil(t, plan)
	require.True(t, plan.PushdownDone)
	require.Equal(t, matchK, exec.LastSeedCandidates(),
		"only K matching seeds may enter EdgeExpand; got %d (kindN=%d)", exec.LastSeedCandidates(), kindN)
	require.LessOrEqual(t, exec.LastSeedCandidates(), matchK)
	require.Less(t, exec.LastSeedCandidates(), kindN/10,
		"seed expansion must be decoupled from kind cardinality")

	// KindScan still walks the kind posting list (O(K_kind)), but expansion is O(matchK).
	require.GreaterOrEqual(t, exec.LastSeedInspections(), kindN)
	require.Equal(t, matchK, exec.LastSeedCandidates())
}

func TestPushdown_Boundary_NoFiltersLeavesPushdownFalse(t *testing.T) {
	idx := traversal.NewGraphIndex()
	idx.AddNode("BLI-1", "backlog_item", map[string]any{"status": "planned"})

	ast, err := traversal.ParseZPARQL(`MATCH (b:backlog_item) RETURN b.id;`)
	require.NoError(t, err)

	planner := traversal.NewQueryPlanner(idx)
	plan, err := planner.PlanAST(ast)
	require.NoError(t, err)
	require.False(t, plan.PushdownDone)
	require.Equal(t, traversal.OpProject, plan.Root.Type)
	require.Empty(t, traversal.PlanScanRoot(plan).Filters)
}

func TestPushdown_Boundary_ORWhereNotPushedAsConjunctiveSeed(t *testing.T) {
	idx := traversal.NewGraphIndex()
	idx.AddNode("BLI-1", "backlog_item", map[string]any{"status": "active"})

	ast, err := traversal.ParseZPARQL(
		`MATCH (b:backlog_item) WHERE b.status = "active" OR b.status = "planned" RETURN b.id;`,
	)
	require.NoError(t, err)

	planner := traversal.NewQueryPlanner(idx)
	plan, err := planner.PlanAST(ast)
	require.NoError(t, err)
	// Disjunctive seed predicates must not be collapsed into a single KindScan equality.
	require.False(t, plan.PushdownDone)
	require.Empty(t, plan.Root.Filters)
}
