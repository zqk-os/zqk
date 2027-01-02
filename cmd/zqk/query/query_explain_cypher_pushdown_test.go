package query

import (
	"bytes"
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/traversal"
)

func TestQueryCmd_ExplainCypherPushdownAndLikeParity(t *testing.T) {
	t.Run("LIKE executes via ExecuteIndexedQuery", func(t *testing.T) {
		idx := traversal.NewGraphIndex()
		idx.AddNode("BLI-1", "backlog_item", map[string]any{"title": "kernel-ops"})
		idx.AddNode("BLI-2", "backlog_item", map[string]any{"title": "ui-ops"})

		ast, err := traversal.ParseZPARQL(`MATCH (b:backlog_item) WHERE b.title LIKE 'kernel-%' RETURN b.id;`)
		require.NoError(t, err)

		res, _, err := ExecuteIndexedQuery(context.Background(), idx, ast)
		require.NoError(t, err)
		require.Len(t, res.Rows, 1)
		require.Equal(t, "BLI-1", res.Rows[0]["b.id"])
	})

	cases := []struct {
		name      string
		query     string
		wantPreds int
	}{
		{
			name:      "ENDS WITH explain pushdown",
			query:     `MATCH (b:backlog_item) WHERE b.title ENDS WITH "-HIT" RETURN b.id;`,
			wantPreds: 1,
		},
		{
			name:      "IS NULL explain pushdown",
			query:     `MATCH (b:backlog_item) WHERE b.archived_at IS NULL RETURN b.id;`,
			wantPreds: 1,
		},
		{
			name:      "BETWEEN explain pushdown",
			query:     `MATCH (b:backlog_item) WHERE b.points BETWEEN 1 AND 5 RETURN b.id;`,
			wantPreds: 1,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tmpDir := t.TempDir()
			t.Cleanup(func() { _ = storage.RunProjectTestTeardown(storage.TempProjectTeardown(tmpDir, nil)) })
			t.Setenv("ZQK_PROJECT_ROOT", "")
			t.Setenv("ZQK_TEST_ROOT", tmpDir)

			cmd := NewQueryCmd()
			var buf bytes.Buffer
			cmd.SetOut(&buf)
			cmd.SetErr(&buf)
			cmd.SetArgs([]string{tc.query, "--explain"})

			require.NoError(t, cmd.ExecuteContext(context.Background()))
			out := buf.String()
			require.Contains(t, out, "pushdown_done=true")
			require.Contains(t, out, `"pushdown_predicates"`)

			var plan traversal.PhysicalPlan
			require.NoError(t, json.Unmarshal([]byte(extractJSONObject(out)), &plan))
			require.True(t, plan.PushdownDone)
			seed := traversal.SeedOperator(&plan)
			require.NotNil(t, seed)
			require.Len(t, seed.PushdownPredicates, tc.wantPreds)
		})
	}
}
