package query

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/traversal"
)

func TestExplainAnalyzeReport_OperatorsPresentForKindScan(t *testing.T) {
	tmpDir := t.TempDir()
	t.Cleanup(func() { _ = storage.RunProjectTestTeardown(storage.TempProjectTeardown(tmpDir, nil)) })
	t.Setenv("ZQK_PROJECT_ROOT", "")
	t.Setenv("ZQK_TEST_ROOT", tmpDir)

	cmd := NewQueryCmd()
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetArgs([]string{"--explain-analyze", `MATCH (b:backlog_item) RETURN b.id;`})
	require.NoError(t, cmd.Execute())

	start := bytes.Index(buf.Bytes(), []byte("{"))
	require.GreaterOrEqual(t, start, 0)
	var report ExplainAnalyzeReport
	require.NoError(t, json.Unmarshal(buf.Bytes()[start:], &report))
	require.NotNil(t, report.Plan)
	require.NotNil(t, report.Plan.Root)
	require.Equal(t, traversal.OpKindScan, report.Plan.Root.Type)

	require.NotEmpty(t, report.Operators, "explain-analyze must project structural operators")
	require.Equal(t, string(traversal.OpKindScan), report.Operators[0].OpType)
	require.NotEmpty(t, report.Operators[0].ID)

	// Structure-only contract: no fabricated per-operator rows/elapsed when attribution is absent.
	var raw map[string]any
	require.NoError(t, json.Unmarshal(buf.Bytes()[start:], &raw))
	opsRaw, ok := raw["operators"].([]any)
	require.True(t, ok, "operators array must be present in JSON")
	require.NotEmpty(t, opsRaw)
	first, ok := opsRaw[0].(map[string]any)
	require.True(t, ok)
	_, hasRows := first["rows"]
	_, hasElapsed := first["elapsed_ms"]
	require.False(t, hasRows, "must omit rows when per-operator attribution is unavailable")
	require.False(t, hasElapsed, "must omit elapsed_ms when per-operator attribution is unavailable")
}

func TestOperatorActual_OmitemptyWhenAttributionMissing(t *testing.T) {
	op := OperatorActual{OpType: string(traversal.OpKindScan), ID: "0"}
	data, err := json.Marshal(op)
	require.NoError(t, err)
	var raw map[string]any
	require.NoError(t, json.Unmarshal(data, &raw))
	require.Equal(t, string(traversal.OpKindScan), raw["op_type"])
	require.Equal(t, "0", raw["id"])
	_, hasRows := raw["rows"]
	_, hasElapsed := raw["elapsed_ms"]
	require.False(t, hasRows)
	require.False(t, hasElapsed)
}

func TestCollectOperatorActuals_WalksPlanTree(t *testing.T) {
	plan := &traversal.PhysicalPlan{
		Root: &traversal.PhysicalOperator{
			Type: traversal.OpProject,
			Children: []*traversal.PhysicalOperator{
				{Type: traversal.OpFilter, Children: []*traversal.PhysicalOperator{
					{Type: traversal.OpKindScan},
				}},
			},
		},
	}
	ops := collectOperatorActuals(plan)
	require.Len(t, ops, 3)
	require.Equal(t, []string{"Project", "Filter", "KindScan"}, []string{ops[0].OpType, ops[1].OpType, ops[2].OpType})
	require.Equal(t, []string{"0", "0.0", "0.0.0"}, []string{ops[0].ID, ops[1].ID, ops[2].ID})
	for _, op := range ops {
		require.Nil(t, op.Rows)
		require.Nil(t, op.ElapsedMs)
	}
}
