package traversal_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

func TestPushdown_PlanAST_CypherOpsPushIntoSeed(t *testing.T) {
	idx := traversal.NewGraphIndex()

	cases := []struct {
		name          string
		query         string
		wantPredCount int
		wantSubstr    string
	}{
		{
			name:          "ENDS WITH pushes into KindScan",
			query:         `MATCH (b:backlog_item) WHERE b.title ENDS WITH '-HIT' RETURN b.id`,
			wantPredCount: 1,
			wantSubstr:    `title ENDS WITH "-HIT"`,
		},
		{
			name:          "IS NULL pushes into KindScan",
			query:         `MATCH (b:backlog_item) WHERE b.archived_at IS NULL RETURN b.id`,
			wantPredCount: 1,
			wantSubstr:    `archived_at IS NULL`,
		},
		{
			name:          "BETWEEN pushes into KindScan",
			query:         `MATCH (b:backlog_item) WHERE b.points BETWEEN 1 AND 5 RETURN b.id`,
			wantPredCount: 1,
			wantSubstr:    `points BETWEEN 1 AND 5`,
		},
		{
			name:          "combined equality and Cypher predicates push together",
			query:         `MATCH (b:backlog_item) WHERE b.status = 'active' AND b.title ENDS WITH '-HIT' AND b.archived_at IS NULL AND b.points BETWEEN 1 AND 5 RETURN b.id`,
			wantPredCount: 3,
			wantSubstr:    `status == "active"`,
		},
		{
			name:          "IndexSeek with ENDS WITH pushes into IndexSeek",
			query:         `MATCH (b:backlog_item {id: 'B-1'}) WHERE b.title ENDS WITH '-HIT' RETURN b.id`,
			wantPredCount: 1,
			wantSubstr:    `title ENDS WITH "-HIT"`,
		},
	}

	planner := traversal.NewQueryPlanner(idx)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ast, err := traversal.ParseZPARQL(tc.query)
			require.NoError(t, err)
			plan, err := planner.PlanAST(ast)
			require.NoError(t, err)
			require.True(t, plan.PushdownDone)

			seed := traversal.SeedOperator(plan)
			require.NotNil(t, seed)
			require.Len(t, seed.PushdownPredicates, tc.wantPredCount)
			require.Contains(t, seed.Predicate, tc.wantSubstr)
		})
	}
}

func TestPushdown_CypherOps_EarlyRejectionBoundsEdgeExpand(t *testing.T) {
	const kindN = 200
	const matchK = 3

	buildIndex := func() *traversal.GraphIndex {
		idx := traversal.NewGraphIndex()
		for i := 0; i < kindN; i++ {
			title := fmt.Sprintf("item-%04d", i)
			points := 100 + i
			fields := map[string]any{
				"title":       title,
				"points":      points,
				"archived_at": "2026-01-01T00:00:00Z",
			}
			id := fmt.Sprintf("BLI-%04d", i)
			if i < matchK {
				fields["title"] = fmt.Sprintf("item-%04d-HIT", i)
				fields["points"] = i + 1
				delete(fields, "archived_at")
			}
			idx.AddNode(id, "backlog_item", fields)
			critID := fmt.Sprintf("CRIT-%s", id)
			idx.AddNode(critID, "criteria", map[string]any{"title": critID})
			idx.AddEdge(id, "criteria_refs", critID)
		}
		return idx
	}

	idx := buildIndex()
	queries := []struct {
		name  string
		query string
	}{
		{
			name:  "ENDS WITH early rejection",
			query: `MATCH (b:backlog_item)-[:criteria_refs]->(c:criteria) WHERE b.title ENDS WITH '-HIT' RETURN b.id AS id ORDER BY id`,
		},
		{
			name:  "IS NULL early rejection",
			query: `MATCH (b:backlog_item)-[:criteria_refs]->(c:criteria) WHERE b.archived_at IS NULL RETURN b.id AS id ORDER BY id`,
		},
		{
			name:  "BETWEEN early rejection",
			query: `MATCH (b:backlog_item)-[:criteria_refs]->(c:criteria) WHERE b.points BETWEEN 1 AND 3 RETURN b.id AS id ORDER BY id`,
		},
	}

	for _, tc := range queries {
		t.Run(tc.name, func(t *testing.T) {
			ast, err := traversal.ParseZPARQL(tc.query)
			require.NoError(t, err)

			exec := traversal.NewQueryExecutor(idx)
			res, err := exec.Execute(context.Background(), ast)
			require.NoError(t, err)
			require.Equal(t, matchK, res.Total)
			require.True(t, exec.LastPlan().PushdownDone)
			require.Equal(t, matchK, exec.LastSeedCandidates())
			require.GreaterOrEqual(t, exec.LastSeedInspections(), kindN)
		})
	}
}

func TestPushdown_CypherOps_FailClosedBoundaries(t *testing.T) {
	seedVar := "b"
	nonPushableQueries := []string{
		`MATCH (b:backlog_item) WHERE b.title ENDS WITH '-HIT' OR b.status = 'active' RETURN b.id`,
		`MATCH (b:backlog_item) WHERE b.title ENDS WITH '-HIT' XOR b.status = 'active' RETURN b.id`,
		`MATCH (b:backlog_item) WHERE NOT b.title ENDS WITH '-HIT' RETURN b.id`,
		`MATCH (b:backlog_item) WHERE toLower(b.title) ENDS WITH '-hit' RETURN b.id`,
		`MATCH (b:backlog_item) WHERE b.points NOT BETWEEN 1 AND 5 RETURN b.id`,
		`MATCH (b:backlog_item) WHERE b.points BETWEEN b.min_pts AND b.max_pts RETURN b.id`,
		`MATCH (b:backlog_item)-[:criteria_refs]->(c:criteria) WHERE c.title ENDS WITH '-HIT' RETURN b.id`,
	}

	for _, q := range nonPushableQueries {
		ast, err := traversal.ParseZPARQL(q)
		require.NoError(t, err, q)
		require.Empty(t, traversal.ExtractPredicatePushdown(ast.Where, seedVar), q)
	}

	// Direct helper boundary checks.
	require.Empty(t, traversal.ExtractPredicatePushdown(nil, seedVar))
	require.Empty(t, traversal.ExtractPredicatePushdown(traversal.ComparisonExpr{
		Property: traversal.PropertyRef{Variable: seedVar, Field: "title"},
		Op:       traversal.OpEndsWith,
		Value:    123,
	}, seedVar))

	idx := traversal.NewGraphIndex()
	idx.AddNode("B-1", "backlog_item", map[string]any{"title": "alpha-HIT", "points": 3})
	idx.AddNode("B-2", "backlog_item", map[string]any{"title": "beta", "points": 9, "archived_at": "yes"})

	preds := []traversal.PushdownPredicate{
		{Field: "title", Op: traversal.OpEndsWith, Value: "-HIT"},
		{Field: "archived_at", Op: traversal.OpIsNull},
		{Field: "points", Op: traversal.OpBetween, Low: 1, High: 5},
	}
	require.Equal(t, []string{"B-1"}, traversal.ApplyPushdownPredicates(idx, []string{"B-1", "B-2", "MISSING"}, preds))
	require.Equal(t, []string{"B-1"}, traversal.ApplyPushdownPredicates(idx, []string{"B-1"}, nil))
	require.Nil(t, traversal.ApplyPushdownPredicates(nil, []string{"B-1"}, preds))
	require.Nil(t, traversal.ApplyPushdownPredicates(idx, nil, preds))
	require.False(t, traversal.NodeMatchesPushdownPredicates(nil, preds))
	require.False(t, traversal.NodeMatchesPushdownPredicates(map[string]any{"a": 1}, []traversal.PushdownPredicate{{Field: "", Op: traversal.OpIsNull}}))
	require.False(t, traversal.NodeMatchesPushdownPredicates(map[string]any{"a": 1}, []traversal.PushdownPredicate{{Field: "a", Op: traversal.OpRegex, Value: "1"}}))
}
