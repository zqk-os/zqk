package traversal_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

func likeTestIndex() *traversal.GraphIndex {
	idx := traversal.NewGraphIndex()
	idx.AddNode("B-1", "backlog_item", map[string]any{"title": "kernel-v1.0_alpha", "like": "yes"})
	idx.AddNode("B-2", "backlog_item", map[string]any{"title": "kernel-v2.0_beta", "like": "no"})
	idx.AddNode("B-3", "backlog_item", map[string]any{"title": "100%_complete"})
	idx.AddNode("B-4", "backlog_item", map[string]any{"title": "multi\nline-hit"})
	idx.AddNode("B-NIL", "backlog_item", map[string]any{})
	return idx
}

func TestExecute_LikeAndNotLike(t *testing.T) {
	idx := likeTestIndex()

	cases := []struct {
		name  string
		query string
		want  []string
	}{
		{
			name:  "percent wildcard prefix and suffix",
			query: `MATCH (b:backlog_item) WHERE b.title LIKE 'kernel-%' RETURN b.id ORDER BY b.id`,
			want:  []string{"B-1", "B-2"},
		},
		{
			name:  "underscore single-char wildcard and literal dot",
			query: `MATCH (b:backlog_item) WHERE b.title LIKE 'kernel-v_.0_%' RETURN b.id ORDER BY b.id`,
			want:  []string{"B-1", "B-2"},
		},
		{
			name:  "regex metacharacters are escaped literally",
			query: `MATCH (b:backlog_item) WHERE b.title LIKE 'kernel-v1.0_alpha' RETURN b.id ORDER BY b.id`,
			want:  []string{"B-1"},
		},
		{
			name:  "escaped percent and underscore match literally",
			query: `MATCH (b:backlog_item) WHERE b.title LIKE '100\%\_complete' RETURN b.id ORDER BY b.id`,
			want:  []string{"B-3"},
		},
		{
			name:  "multiline string matches percent wildcard",
			query: `MATCH (b:backlog_item) WHERE b.title LIKE 'multi%hit' RETURN b.id ORDER BY b.id`,
			want:  []string{"B-4"},
		},
		{
			name:  "postfix NOT LIKE is null-safe",
			query: `MATCH (b:backlog_item) WHERE b.title NOT LIKE 'kernel-%' RETURN b.id ORDER BY b.id`,
			want:  []string{"B-3", "B-4"},
		},
		{
			name:  "prefix NOT LIKE is null-safe",
			query: `MATCH (b:backlog_item) WHERE NOT b.title like 'kernel-%' RETURN b.id ORDER BY b.id`,
			want:  []string{"B-3", "B-4"},
		},
		{
			name:  "like remains valid as property name",
			query: `MATCH (b:backlog_item) WHERE b.like = 'yes' RETURN b.id ORDER BY b.id`,
			want:  []string{"B-1"},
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

func TestExecute_LikeNonStringFailsClosed(t *testing.T) {
	idx := traversal.NewGraphIndex()
	idx.AddNode("B-NUM", "backlog_item", map[string]any{"score": 42})

	ast, err := traversal.ParseZPARQL(`MATCH (b:backlog_item) WHERE b.score LIKE '4%' RETURN b.id`)
	require.NoError(t, err)

	_, err = traversal.NewQueryExecutor(idx).Execute(context.Background(), ast)
	require.Error(t, err)
	require.Contains(t, err.Error(), "LIKE requires string operands")
}
