package traversal_test

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// Aggregates must group by every non-aggregate RETURN projection
// (BLI-1798277239710658000-d2bf7f2b / PRI-1798277239622914000-d04d8e55).

func groupingIndex() *traversal.GraphIndex {
	idx := traversal.NewGraphIndex()
	idx.AddNode("G1", "priority_plan", map[string]any{"status": "active", "tier": "P1", "active_order": 3})
	idx.AddNode("G2", "priority_plan", map[string]any{"status": "active", "tier": "P2", "active_order": 10})
	idx.AddNode("G3", "priority_plan", map[string]any{"status": "complete", "tier": "P1", "active_order": 7})
	idx.AddNode("G4", "priority_plan", map[string]any{"status": "complete", "tier": "P1", "active_order": nil})
	idx.AddNode("G5", "priority_plan", map[string]any{"status": "complete", "tier": "P2", "active_order": 9})
	idx.AddNode("G6", "priority_plan", map[string]any{"tier": "P1", "active_order": 1})
	idx.AddNode("G7", "priority_plan", map[string]any{"status": "grooming", "tier": "P2"})
	return idx
}

func TestExecute_AggregatesGroupByNonAggregateProjections(t *testing.T) {
	cases := []struct {
		name  string
		query string
		want  []map[string]any
	}{
		{"single key in first-seen order", `MATCH (p:priority_plan) RETURN p.status, count(p)`, []map[string]any{
			{"p.status": "active", "p": 2}, {"p.status": "complete", "p": 3}, {"p.status": nil, "p": 1}, {"p.status": "grooming", "p": 1},
		}},
		{"multiple keys", `MATCH (p:priority_plan) RETURN p.status AS status, p.tier AS tier, count(*) AS n ORDER BY status, tier`, []map[string]any{
			{"status": nil, "tier": "P1", "n": 1}, {"status": "active", "tier": "P1", "n": 1}, {"status": "active", "tier": "P2", "n": 1},
			{"status": "complete", "tier": "P1", "n": 2}, {"status": "complete", "tier": "P2", "n": 1}, {"status": "grooming", "tier": "P2", "n": 1},
		}},
		{"collect min max per group", `MATCH (p:priority_plan) RETURN p.status AS status, collect(p.id) AS ids, min(p.active_order) AS lo, max(p.active_order) AS hi ORDER BY status`, []map[string]any{
			{"status": nil, "ids": []any{"G6"}, "lo": 1, "hi": 1},
			{"status": "active", "ids": []any{"G1", "G2"}, "lo": 3, "hi": 10},
			{"status": "complete", "ids": []any{"G3", "G4", "G5"}, "lo": 7, "hi": 9},
			{"status": "grooming", "ids": []any{"G7"}, "lo": nil, "hi": nil},
		}},
		{"literal column does not split groups", `MATCH (p:priority_plan) RETURN p.tier AS tier, 'x' AS tag, count(*) AS n ORDER BY tier`, []map[string]any{
			{"tier": "P1", "tag": "x", "n": 4}, {"tier": "P2", "tag": "x", "n": 3},
		}},
		{"grouping key shares aggregate expression", `MATCH (p:priority_plan) WHERE p.tier = 'P2' RETURN p.status, count(p.status)`, []map[string]any{
			{"p.status": "active", "count(p.status)": 1}, {"p.status": "complete", "count(p.status)": 1}, {"p.status": "grooming", "count(p.status)": 1},
		}},
		{"empty input with keys yields no rows", `MATCH (p:priority_plan) WHERE p.status = 'none' RETURN p.status, count(p)`, []map[string]any{}},
		{"empty input without keys yields one row", `MATCH (p:priority_plan) WHERE p.status = 'none' RETURN count(*) AS n`, []map[string]any{{"n": 0}}},
	}
	idx := groupingIndex()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, executeRows(t, idx, tc.query).Rows)
		})
	}
}

func TestExecute_GroupedCountsSumToTotal(t *testing.T) {
	idx := groupingIndex()
	total := executeRows(t, idx, `MATCH (p:priority_plan) RETURN count(*) AS n`).Rows[0]["n"]
	sum := 0
	for _, row := range executeRows(t, idx, `MATCH (p:priority_plan) RETURN p.status AS status, count(*) AS n`).Rows {
		sum += row["n"].(int)
	}
	require.Equal(t, 7, total)
	require.Equal(t, total, sum)
}

func rankedStatusIndex() *traversal.GraphIndex {
	idx := traversal.NewGraphIndex()
	for status, n := range map[string]int{"big": 10, "small": 9, "tiny": 1} {
		for i := 0; i < n; i++ {
			idx.AddNode(fmt.Sprintf("R-%s-%02d", status, i), "backlog_item", map[string]any{"status": status})
		}
	}
	return idx
}

func TestExecute_GroupedAggregatesWithDistinctOrderAndLimit(t *testing.T) {
	cases := []struct {
		name  string
		query string
		want  []map[string]any
	}{
		{"order by count desc is numeric", `MATCH (b:backlog_item) RETURN b.status AS status, count(b) AS n ORDER BY n DESC`, []map[string]any{
			{"status": "big", "n": 10}, {"status": "small", "n": 9}, {"status": "tiny", "n": 1},
		}},
		{"distinct keeps one row per group", `MATCH (b:backlog_item) RETURN DISTINCT b.status AS status, count(b) AS n ORDER BY n ASC`, []map[string]any{
			{"status": "tiny", "n": 1}, {"status": "small", "n": 9}, {"status": "big", "n": 10},
		}},
		{"limit applies to groups", `MATCH (b:backlog_item) RETURN b.status AS status, count(b) AS n ORDER BY n DESC LIMIT 2`, []map[string]any{
			{"status": "big", "n": 10}, {"status": "small", "n": 9},
		}},
		{"offset applies to groups", `MATCH (b:backlog_item) RETURN b.status AS status, count(b) AS n ORDER BY n DESC SKIP 1 LIMIT 1`, []map[string]any{
			{"status": "small", "n": 9},
		}},
	}
	idx := rankedStatusIndex()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res := executeRows(t, idx, tc.query)
			require.Equal(t, tc.want, res.Rows)
		})
	}
	require.Equal(t, 3, executeRows(t, idx, `MATCH (b:backlog_item) RETURN b.status, count(b) LIMIT 1`).Total)
}

func TestExecute_GroupingAdversarialKeys(t *testing.T) {
	idx := traversal.NewGraphIndex()
	idx.AddNode("K-INT", "goal", map[string]any{"code": 1})
	idx.AddNode("K-STR", "goal", map[string]any{"code": "1"})
	idx.AddNode("K-STR-2", "goal", map[string]any{"code": "1"})
	idx.AddNode("PLAN-A", "priority_plan", map[string]any{})
	idx.AddNode("PLAN-B", "priority_plan", map[string]any{})
	for _, edge := range [][2]string{{"BLI-A1", "PLAN-A"}, {"BLI-A2", "PLAN-A"}, {"BLI-B1", "PLAN-B"}} {
		idx.AddNode(edge[0], "backlog_item", map[string]any{"priority_plan_ref": edge[1]})
		idx.AddEdge(edge[0], "priority_plan_ref", edge[1])
	}

	require.Equal(t, []map[string]any{{"g.code": 1, "n": 1}, {"g.code": "1", "n": 2}},
		executeRows(t, idx, `MATCH (g:goal) RETURN g.code, count(*) AS n`).Rows)
	require.Equal(t, []map[string]any{{"plan": "PLAN-A", "items": []any{"BLI-A1", "BLI-A2"}}, {"plan": "PLAN-B", "items": []any{"BLI-B1"}}},
		executeRows(t, idx, `MATCH (b:backlog_item)-[:priority_plan_ref]->(p:priority_plan) RETURN p.id AS plan, collect(b.id) AS items ORDER BY plan`).Rows)
}
