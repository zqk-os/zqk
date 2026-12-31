package traversal_test

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

func scalarListTestIndex() *traversal.GraphIndex {
	idx := traversal.NewGraphIndex()
	idx.AddNode("REQ-1", "requirement", map[string]any{"status": "active", "priority": 1})
	idx.AddNode("REQ-2", "requirement", map[string]any{"status": "draft", "priority": 2})
	idx.AddNode("REQ-3", "requirement", map[string]any{"status": "active", "priority": 3})

	idx.AddNode("P-1", "priority_plan", map[string]any{
		"title":            "  Kernel Query Engine  ",
		"requirement_refs": []string{"REQ-1", "REQ-2"},
		"tags":             []any{"p0", "kernel"},
		"scores":           []any{2, 4, 6},
	})
	idx.AddNode("P-2", "priority_plan", map[string]any{
		"title":            "UI Polish",
		"requirement_refs": []string{"REQ-3"},
		"tags":             []any{"ui", ""},
		"scores":           []any{15},
	})
	idx.AddNode("P-EMPTY", "priority_plan", map[string]any{
		"title":            "",
		"requirement_refs": []string{},
		"tags":             []any{},
		"scores":           []any{},
	})
	idx.AddNode("P-NIL", "priority_plan", map[string]any{})
	return idx
}

func TestExecute_ScalarFunctionsInWhereAndReturn(t *testing.T) {
	idx := scalarListTestIndex()

	t.Run("RETURN scalar functions including nil inputs", func(t *testing.T) {
		res := executeRows(t, idx, `
			MATCH (p:priority_plan)
			RETURN p.id AS id,
			       toLower(trim(p.title)) AS norm,
			       toUpper(p.title) AS upper,
			       size(p.requirement_refs) AS req_count,
			       size(trim(p.title)) AS title_len
			ORDER BY id`)
		require.Equal(t, []map[string]any{
			{"id": "P-1", "norm": "kernel query engine", "upper": "  KERNEL QUERY ENGINE  ", "req_count": 2, "title_len": 19},
			{"id": "P-2", "norm": "ui polish", "upper": "UI POLISH", "req_count": 1, "title_len": 9},
			{"id": "P-EMPTY", "norm": "", "upper": "", "req_count": 0, "title_len": 0},
			{"id": "P-NIL", "norm": nil, "upper": nil, "req_count": nil, "title_len": nil},
		}, res.Rows)
	})

	t.Run("WHERE scalar functions", func(t *testing.T) {
		res := executeRows(t, idx, `
			MATCH (p:priority_plan)
			WHERE toLower(trim(p.title)) STARTS WITH 'kernel' AND size(p.requirement_refs) BETWEEN 1 AND 3
			RETURN p.id AS id`)
		require.Equal(t, []map[string]any{{"id": "P-1"}}, res.Rows)
	})
}

func TestExecute_ListPredicatesInWhereAndReturn(t *testing.T) {
	idx := scalarListTestIndex()

	cases := []struct {
		name  string
		query string
		want  []string
	}{
		{
			name:  "any over ref array string values",
			query: `MATCH (p:priority_plan) WHERE any(r IN p.requirement_refs WHERE r = 'REQ-3') RETURN p.id ORDER BY p.id`,
			want:  []string{"P-2"},
		},
		{
			name:  "any over ref array dereferencing node properties",
			query: `MATCH (p:priority_plan) WHERE any(r IN p.requirement_refs WHERE r.status = 'draft') RETURN p.id ORDER BY p.id`,
			want:  []string{"P-1"},
		},
		{
			name:  "all over tags non-empty includes empty list",
			query: `MATCH (p:priority_plan) WHERE all(t IN p.tags WHERE t <> '') RETURN p.id ORDER BY p.id`,
			want:  []string{"P-1", "P-EMPTY"},
		},
		{
			name:  "none over numeric scores",
			query: `MATCH (p:priority_plan) WHERE none(s IN p.scores WHERE s > 10) RETURN p.id ORDER BY p.id`,
			want:  []string{"P-1", "P-EMPTY"},
		},
		{
			name:  "single over ref array dereferencing node properties",
			query: `MATCH (p:priority_plan) WHERE single(r IN p.requirement_refs WHERE r.status = 'active') RETURN p.id ORDER BY p.id`,
			want:  []string{"P-1", "P-2"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res := executeRows(t, idx, tc.query)
			got := make([]string, 0, len(res.Rows))
			for _, row := range res.Rows {
				got = append(got, row["p.id"].(string))
			}
			require.Equal(t, tc.want, got)
		})
	}

	t.Run("RETURN list predicates including nil list", func(t *testing.T) {
		res := executeRows(t, idx, `
			MATCH (p:priority_plan)
			RETURN p.id AS id,
			       any(r IN p.requirement_refs WHERE r.status = 'active') AS has_active,
			       all(t IN p.tags WHERE t <> '') AS all_non_empty,
			       none(s IN p.scores WHERE s > 10) AS none_gt_10,
			       single(r IN p.requirement_refs WHERE r.status = 'active') AS one_active
			ORDER BY id`)
		require.Equal(t, []map[string]any{
			{"id": "P-1", "has_active": true, "all_non_empty": true, "none_gt_10": true, "one_active": true},
			{"id": "P-2", "has_active": true, "all_non_empty": false, "none_gt_10": false, "one_active": true},
			{"id": "P-EMPTY", "has_active": false, "all_non_empty": true, "none_gt_10": true, "one_active": false},
			{"id": "P-NIL", "has_active": nil, "all_non_empty": nil, "none_gt_10": nil, "one_active": nil},
		}, res.Rows)
	})
}

func TestParseAndExecute_UnsupportedFunctionAndTypeErrors(t *testing.T) {
	idx := scalarListTestIndex()

	for _, q := range []string{
		`MATCH (p:priority_plan) WHERE unknownFn(p.title) = 'x' RETURN p.id`,
		`MATCH (p:priority_plan) RETURN unknownFn(p.title) AS out`,
	} {
		_, err := traversal.ParseZPARQL(q)
		require.Error(t, err)
		var unsupported *traversal.UnsupportedFunctionError
		require.True(t, errors.As(err, &unsupported), "expected UnsupportedFunctionError, got %T: %v", err, err)
		require.Equal(t, "unknownFn", unsupported.Name)
		require.Contains(t, err.Error(), "toLower")
		require.Contains(t, err.Error(), "single")
	}

	t.Run("non-string passed to toLower returns error", func(t *testing.T) {
		ast, err := traversal.ParseZPARQL(`MATCH (p:priority_plan) RETURN toLower(123) AS bad`)
		require.NoError(t, err)
		_, err = traversal.NewQueryExecutor(idx).Execute(context.Background(), ast)
		require.Error(t, err)
		require.Contains(t, err.Error(), "toLower requires a string operand")
	})

	t.Run("non-list passed to any returns error", func(t *testing.T) {
		ast, err := traversal.ParseZPARQL(`MATCH (p:priority_plan) WHERE any(x IN p.title WHERE x = 'a') RETURN p.id`)
		require.NoError(t, err)
		_, err = traversal.NewQueryExecutor(idx).Execute(context.Background(), ast)
		require.Error(t, err)
		require.Contains(t, err.Error(), "any requires a list operand")
	})
}
