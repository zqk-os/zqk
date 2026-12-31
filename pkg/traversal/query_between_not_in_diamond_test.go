package traversal_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

func betweenTestIndex() *traversal.GraphIndex {
	idx := traversal.NewGraphIndex()
	idx.AddNode("B-1", "backlog_item", map[string]any{
		"status":     "active",
		"points":     1,
		"min_pts":    1,
		"max_pts":    3,
		"created_at": "2026-01-01T00:00:00Z",
		"tag":        "alpha",
	})
	idx.AddNode("B-2", "backlog_item", map[string]any{
		"status":     "complete",
		"points":     5,
		"min_pts":    2,
		"max_pts":    6,
		"created_at": "2026-01-15T12:00:00Z",
		"tag":        "beta",
	})
	idx.AddNode("B-3", "backlog_item", map[string]any{
		"status":     "blocked",
		"points":     10,
		"min_pts":    1,
		"max_pts":    5,
		"created_at": time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC),
		"tag":        "gamma",
	})
	idx.AddNode("B-NIL", "backlog_item", map[string]any{
		"status": "draft",
	})
	idx.AddNode("B-MIXED", "backlog_item", map[string]any{
		"status":     "active",
		"points":     "not-a-number",
		"created_at": "invalid-date",
	})
	return idx
}

func TestExecute_BetweenNotInAndDiamondOperators(t *testing.T) {
	idx := betweenTestIndex()
	cases := []struct {
		name  string
		query string
		want  []string
	}{
		{
			name:  "diamond not equal",
			query: `MATCH (b:backlog_item) WHERE b.status <> 'active' AND b.status <> 'draft' RETURN b.id ORDER BY b.id`,
			want:  []string{"B-2", "B-3"},
		},
		{
			name:  "postfix NOT IN excludes listed and nil values",
			query: `MATCH (b:backlog_item) WHERE b.tag NOT IN ['alpha', 'gamma'] RETURN b.id ORDER BY b.id`,
			want:  []string{"B-2"},
		},
		{
			name:  "NOT (NOT IN) is null-safe",
			query: `MATCH (b:backlog_item) WHERE NOT (b.tag NOT IN ['alpha', 'gamma']) RETURN b.id ORDER BY b.id`,
			want:  []string{"B-1", "B-3"},
		},
		{
			name:  "postfix NOT IN empty list matches non-nil",
			query: `MATCH (b:backlog_item) WHERE b.tag NOT IN [] RETURN b.id ORDER BY b.id`,
			want:  []string{"B-1", "B-2", "B-3"},
		},
		{
			name:  "BETWEEN inclusive numeric bounds",
			query: `MATCH (b:backlog_item) WHERE b.points BETWEEN 1 AND 5 RETURN b.id ORDER BY b.id`,
			want:  []string{"B-1", "B-2"},
		},
		{
			name:  "BETWEEN composes with timestamps",
			query: `MATCH (b:backlog_item) WHERE b.created_at BETWEEN '2026-01-01' AND '2026-01-31T23:59:59Z' RETURN b.id ORDER BY b.id`,
			want:  []string{"B-1", "B-2"},
		},
		{
			name:  "BETWEEN with right-hand property refs",
			query: `MATCH (b:backlog_item) WHERE b.points BETWEEN b.min_pts AND b.max_pts RETURN b.id ORDER BY b.id`,
			want:  []string{"B-1", "B-2"},
		},
		{
			name:  "BETWEEN precedence with AND and OR",
			query: `MATCH (b:backlog_item) WHERE b.points BETWEEN 1 AND 5 AND b.status = 'complete' OR b.status = 'blocked' RETURN b.id ORDER BY b.id`,
			want:  []string{"B-2", "B-3"},
		},
		{
			name:  "NOT BETWEEN is null-safe",
			query: `MATCH (b:backlog_item) WHERE NOT b.points BETWEEN 1 AND 5 RETURN b.id ORDER BY b.id`,
			want:  []string{"B-3"},
		},
		{
			name:  "postfix NOT BETWEEN is null-safe",
			query: `MATCH (b:backlog_item) WHERE b.points NOT BETWEEN 1 AND 5 RETURN b.id ORDER BY b.id`,
			want:  []string{"B-3"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res := executeRows(t, idx, tc.query)
			got := make([]string, 0, len(res.Rows))
			for _, row := range res.Rows {
				got = append(got, row["b.id"].(string))
			}
			require.Equal(t, tc.want, got)
		})
	}
}

func TestParseAndExecute_BetweenNotInBoundaryErrors(t *testing.T) {
	idx := betweenTestIndex()

	t.Run("BETWEEN missing AND returns syntax error", func(t *testing.T) {
		_, err := traversal.ParseZPARQL(`MATCH (b:backlog_item) WHERE b.points BETWEEN 1 RETURN b.id`)
		require.Error(t, err)
		require.Contains(t, err.Error(), traversal.ErrCodeZPARQLSyntaxError)
	})

	t.Run("NOT IN non-list literal returns error", func(t *testing.T) {
		ast, err := traversal.ParseZPARQL(`MATCH (b:backlog_item) WHERE b.status NOT IN 'active' RETURN b.id`)
		require.NoError(t, err)
		_, err = traversal.NewQueryExecutor(idx).Execute(context.Background(), ast)
		require.Error(t, err)
		require.Contains(t, err.Error(), "NOT IN operator requires list literal")
	})

	t.Run("BETWEEN unbound right-hand ref returns undefined projection error", func(t *testing.T) {
		_, err := traversal.ParseZPARQL(`MATCH (b:backlog_item) WHERE b.points BETWEEN 1 AND missing.upper RETURN b.id`)
		require.Error(t, err)
		require.Contains(t, err.Error(), traversal.ErrCodeZPARQLUndefinedProjection)
	})
}
