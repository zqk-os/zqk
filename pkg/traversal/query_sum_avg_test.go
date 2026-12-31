package traversal_test

import (
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

func sumAvgTestIndex() *traversal.GraphIndex {
	idx := traversal.NewGraphIndex()
	idx.AddNode("B-1", "backlog_item", map[string]any{"status": "active", "points": 2})
	idx.AddNode("B-2", "backlog_item", map[string]any{"status": "active", "points": 4.5})
	idx.AddNode("B-3", "backlog_item", map[string]any{"status": "active", "points": nil})
	idx.AddNode("B-4", "backlog_item", map[string]any{"status": "active", "points": "not-numeric"})
	idx.AddNode("B-5", "backlog_item", map[string]any{"status": "complete", "points": "3.5"})
	idx.AddNode("B-6", "backlog_item", map[string]any{"status": "complete", "points": 6.5})
	idx.AddNode("B-7", "backlog_item", map[string]any{"status": "grooming"})
	return idx
}

func TestExecute_SumAndAvgAggregates(t *testing.T) {
	idx := sumAvgTestIndex()

	cases := []struct {
		name  string
		query string
		want  []map[string]any
	}{
		{
			name:  "unfiltered sum and avg skip nil and non-numeric",
			query: `MATCH (b:backlog_item) RETURN SUM(b.points) AS total, AVG(b.points) AS mean`,
			want:  []map[string]any{{"total": 16.5, "mean": 4.125}},
		},
		{
			name:  "grouped sum and avg by status",
			query: `MATCH (b:backlog_item) RETURN b.status AS status, SUM(b.points) AS total, AVG(b.points) AS mean ORDER BY status`,
			want: []map[string]any{
				{"status": "active", "total": 6.5, "mean": 3.25},
				{"status": "complete", "total": 10.0, "mean": 5.0},
				{"status": "grooming", "total": 0.0, "mean": nil},
			},
		},
		{
			name:  "empty set without grouping yields zero sum and nil avg",
			query: `MATCH (b:backlog_item) WHERE b.status = 'missing' RETURN SUM(b.points) AS total, AVG(b.points) AS mean`,
			want:  []map[string]any{{"total": 0.0, "mean": nil}},
		},
		{
			name:  "empty set with grouping yields no rows",
			query: `MATCH (b:backlog_item) WHERE b.status = 'missing' RETURN b.status AS status, SUM(b.points) AS total, AVG(b.points) AS mean`,
			want:  []map[string]any{},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, executeRows(t, idx, tc.query).Rows)
		})
	}

	t.Run("SUM and AVG reject star operand", func(t *testing.T) {
		for _, q := range []string{
			`MATCH (b:backlog_item) RETURN SUM(*)`,
			`MATCH (b:backlog_item) RETURN AVG(*)`,
		} {
			_, err := traversal.ParseZPARQL(q)
			require.Error(t, err)
			require.Contains(t, err.Error(), traversal.ErrCodeZPARQLSyntaxError)
		}
	})
}
