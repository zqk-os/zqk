package traversal_test

import (
	"context"
	"fmt"
	"sort"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// Ordering comparisons must never match unset or null operands
// (BLI-1798277239701498000-7aa98465 / PRI-1798277239622914000-d04d8e55).

func nullSafeOrderingIndex() *traversal.GraphIndex {
	idx := traversal.NewGraphIndex()
	idx.AddNode("PLAN-HIGH", "priority_plan", map[string]any{"status": "active", "active_order": 200000})
	idx.AddNode("PLAN-LOW", "priority_plan", map[string]any{"status": "active", "active_order": int64(5)})
	idx.AddNode("PLAN-FLOAT", "priority_plan", map[string]any{"status": "complete", "active_order": 150000.5})
	idx.AddNode("PLAN-NUMSTR", "priority_plan", map[string]any{"status": "complete", "active_order": "120000"})
	idx.AddNode("PLAN-NULL", "priority_plan", map[string]any{"status": "active", "active_order": nil})
	idx.AddNode("PLAN-MISSING", "priority_plan", map[string]any{"status": "active"})
	idx.AddNode("PLAN-WORD", "priority_plan", map[string]any{"status": "grooming", "active_order": "first"})
	idx.AddNode("PLAN-BOOL", "priority_plan", map[string]any{"status": "grooming", "active_order": true})
	idx.AddNode("GOAL-UNSET", "goal", map[string]any{"status": "active"})
	return idx
}

func executeRows(t *testing.T, idx *traversal.GraphIndex, query string) *traversal.QueryResult {
	t.Helper()
	ast, err := traversal.ParseZPARQL(query)
	require.NoError(t, err, query)
	res, err := traversal.NewQueryExecutor(idx).Execute(context.Background(), ast)
	require.NoError(t, err, query)
	return res
}

func sortedColumn(t *testing.T, idx *traversal.GraphIndex, query, header string) []string {
	t.Helper()
	res := executeRows(t, idx, query)
	out := make([]string, 0, len(res.Rows))
	for _, row := range res.Rows {
		out = append(out, fmt.Sprint(row[header]))
	}
	sort.Strings(out)
	return out
}

func TestExecute_OrderingComparisonsAreNullSafe(t *testing.T) {
	cases := []struct {
		name  string
		query string
		want  []string
	}{
		{"gte kind scan", `MATCH (p:priority_plan) WHERE p.active_order >= 100000 RETURN p.id`, []string{"PLAN-FLOAT", "PLAN-HIGH", "PLAN-NUMSTR"}},
		{"gt excludes boundary", `MATCH (p:priority_plan) WHERE p.active_order > 200000 RETURN p.id`, []string{}},
		{"lt never matches unset", `MATCH (p:priority_plan) WHERE p.active_order < 100000 RETURN p.id`, []string{"PLAN-LOW"}},
		{"lte boundary", `MATCH (p:priority_plan) WHERE p.active_order <= 5 RETURN p.id`, []string{"PLAN-LOW"}},
		{"untyped scan", `MATCH (p) WHERE p.active_order >= 100000 RETURN p.id`, []string{"PLAN-FLOAT", "PLAN-HIGH", "PLAN-NUMSTR"}},
		{"index seek on null field", `MATCH (p:priority_plan) WHERE p.id = 'PLAN-NULL' AND p.active_order >= 0 RETURN p.id`, []string{}},
		{"index seek on missing field", `MATCH (p:priority_plan {id: 'PLAN-MISSING'}) WHERE p.active_order < 1000000 RETURN p.id`, []string{}},
		{"inline pushdown filter", `MATCH (p:priority_plan {status: 'active'}) WHERE p.active_order >= 100000 RETURN p.id`, []string{"PLAN-HIGH"}},
		{"where equality pushdown", `MATCH (p:priority_plan) WHERE p.status = 'active' AND p.active_order < 1000000 RETURN p.id`, []string{"PLAN-HIGH", "PLAN-LOW"}},
		{"not keeps null unknown", `MATCH (p:priority_plan) WHERE NOT (p.active_order >= 100000) RETURN p.id`, []string{"PLAN-LOW"}},
		{"or rescues unknown", `MATCH (p:priority_plan) WHERE p.active_order >= 100000 OR p.id = 'PLAN-NULL' RETURN p.id`, []string{"PLAN-FLOAT", "PLAN-HIGH", "PLAN-NULL", "PLAN-NUMSTR"}},
		{"is null selects unset explicitly", `MATCH (p:priority_plan) WHERE p.active_order IS NULL RETURN p.id`, []string{"PLAN-MISSING", "PLAN-NULL"}},
	}
	idx := nullSafeOrderingIndex()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, sortedColumn(t, idx, tc.query, "p.id"))
		})
	}
}

func TestExecute_OrderingComparisonsNullAndMixedOperands(t *testing.T) {
	cases := []struct {
		name  string
		query string
		want  []string
	}{
		{"null literal gte", `MATCH (p:priority_plan) WHERE p.active_order >= null RETURN p.id AS id`, []string{}},
		{"null literal lt", `MATCH (p:priority_plan) WHERE p.active_order < null RETURN p.id AS id`, []string{}},
		{"not null literal", `MATCH (p:priority_plan) WHERE NOT (p.active_order <= null) RETURN p.id AS id`, []string{}},
		{"string literal compares strings only", `MATCH (p:priority_plan) WHERE p.active_order >= 'a' RETURN p.id AS id`, []string{"PLAN-WORD"}},
		{"numeric string literal compares numbers", `MATCH (p:priority_plan) WHERE p.active_order > '100000' RETURN p.id AS id`, []string{"PLAN-FLOAT", "PLAN-HIGH", "PLAN-NUMSTR", "PLAN-WORD"}},
		{"boolean literal compares booleans only", `MATCH (p:priority_plan) WHERE p.active_order > false RETURN p.id AS id`, []string{"PLAN-BOOL"}},
		{"right ref null on right side", `MATCH (a:priority_plan), (b:priority_plan) WHERE a.id = 'PLAN-LOW' AND a.active_order < b.active_order RETURN b.id AS id`, []string{"PLAN-FLOAT", "PLAN-HIGH", "PLAN-NUMSTR"}},
		{"right ref null on left side", `MATCH (a:priority_plan), (b:priority_plan) WHERE a.id = 'PLAN-NULL' AND a.active_order < b.active_order RETURN b.id AS id`, []string{}},
		{"right ref not stays unknown", `MATCH (a:priority_plan), (b:priority_plan) WHERE b.id = 'PLAN-MISSING' AND NOT (a.active_order >= b.active_order) RETURN a.id AS id`, []string{}},
	}
	idx := nullSafeOrderingIndex()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, sortedColumn(t, idx, tc.query, "id"))
		})
	}
}

func TestExecute_OrderingCaseBranchTreatsNullAsNotTrue(t *testing.T) {
	res := executeRows(t, nullSafeOrderingIndex(),
		`MATCH (p:priority_plan) WHERE p.id IN ['PLAN-HIGH', 'PLAN-NULL', 'PLAN-MISSING'] RETURN p.id, CASE WHEN p.active_order >= 100000 THEN 'big' ELSE 'other' END AS size ORDER BY p.id`)
	require.Equal(t, []map[string]any{
		{"p.id": "PLAN-HIGH", "size": "big"},
		{"p.id": "PLAN-MISSING", "size": "other"},
		{"p.id": "PLAN-NULL", "size": "other"},
	}, res.Rows)
}

func TestExecute_EqualityAndInequalityAreNullSafe(t *testing.T) {
	cases := []struct {
		name  string
		query string
		want  []string
	}{
		{"neq excludes unset and null", `MATCH (p:priority_plan) WHERE p.active_order != 5 RETURN p.id`, []string{"PLAN-BOOL", "PLAN-FLOAT", "PLAN-HIGH", "PLAN-NUMSTR", "PLAN-WORD"}},
		{"diamond neq excludes unset and null", `MATCH (p:priority_plan) WHERE p.active_order <> 5 RETURN p.id`, []string{"PLAN-BOOL", "PLAN-FLOAT", "PLAN-HIGH", "PLAN-NUMSTR", "PLAN-WORD"}},
		{"not eq excludes unset and null", `MATCH (p:priority_plan) WHERE NOT (p.active_order = 5) RETURN p.id`, []string{"PLAN-BOOL", "PLAN-FLOAT", "PLAN-HIGH", "PLAN-NUMSTR", "PLAN-WORD"}},
		{"eq null literal never matches", `MATCH (p:priority_plan) WHERE p.active_order = null RETURN p.id`, []string{}},
		{"neq null literal never matches", `MATCH (p:priority_plan) WHERE p.active_order != null RETURN p.id`, []string{}},
		{"not eq null literal never matches", `MATCH (p:priority_plan) WHERE NOT (p.active_order = null) RETURN p.id`, []string{}},
		{"inline pushdown null literal never matches", `MATCH (p:priority_plan {active_order: null}) RETURN p.id`, []string{}},
	}
	idx := nullSafeOrderingIndex()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, sortedColumn(t, idx, tc.query, "p.id"))
		})
	}
}
