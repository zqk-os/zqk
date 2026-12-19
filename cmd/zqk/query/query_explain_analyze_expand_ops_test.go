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

func TestExecuteIndexedQuery_RecordsExpandOutputMetrics(t *testing.T) {
	idx := traversal.NewGraphIndex()
	idx.AddNode("BLI-E1", "backlog_item", map[string]any{"id": "BLI-E1"})
	idx.AddNode("CRIT-E1", "criteria", map[string]any{"id": "CRIT-E1"})
	idx.AddNode("CRIT-E2", "criteria", map[string]any{"id": "CRIT-E2"})
	idx.AddEdge("BLI-E1", "criteria_refs", "CRIT-E1")
	idx.AddEdge("BLI-E1", "criteria_refs", "CRIT-E2")
	ast, err := traversal.ParseZPARQL(
		`MATCH (b:backlog_item {id: "BLI-E1"})-[:criteria_refs]->(c:criteria) RETURN b.id, c.id LIMIT 1;`,
	)
	require.NoError(t, err)
	res, plan, err := ExecuteIndexedQuery(context.Background(), idx, ast)
	require.NoError(t, err)
	require.True(t, plan.ExpandMetricsSet)
	require.Equal(t, 2, plan.ExpandOutput, "expansion output must count walked paths before LIMIT")
	require.Equal(t, 1, len(res.Rows))
	require.Equal(t, 2, plan.ProjectOutput, "Project rows stay pre-slice when Limit is present")
	require.True(t, plan.LimitMetricsSet)
	require.Equal(t, 1, plan.LimitOutput)

	ops := collectOperatorActuals(plan, len(res.Rows), 1.0)
	var expand *OperatorActual
	for i := range ops {
		if ops[i].OpType == string(traversal.OpEdgeExpand) {
			expand = &ops[i]
		}
	}
	require.NotNil(t, expand)
	require.NotNil(t, expand.Rows)
	require.Equal(t, plan.ExpandOutput, *expand.Rows)
	require.NotNil(t, expand.ElapsedMs)
}

func TestCollectOperatorActuals_ExpandUsesOutputCountsWhenSet(t *testing.T) {
	t.Parallel()
	plan := &traversal.PhysicalPlan{
		Root: &traversal.PhysicalOperator{
			Type: traversal.OpProject,
			Children: []*traversal.PhysicalOperator{{
				Type:     traversal.OpEdgeExpand,
				Children: []*traversal.PhysicalOperator{{Type: traversal.OpIndexSeek}},
			}},
		},
		ExpandOutput:      4,
		ExpandElapsedMs:   0.4,
		ExpandMetricsSet:  true,
		ProjectOutput:     1,
		ProjectElapsedMs:  0.2,
		ProjectMetricsSet: true,
		SeedCandidates:    1,
		SeedMetricsSet:    true,
	}
	ops := collectOperatorActuals(plan, 1, 1.25)
	require.Equal(t, "Project", ops[0].OpType)
	require.Equal(t, 1, *ops[0].Rows)
	require.Equal(t, "EdgeExpand", ops[1].OpType)
	require.Equal(t, 4, *ops[1].Rows)
	require.Equal(t, 0.4, *ops[1].ElapsedMs)
	require.Equal(t, "IndexSeek", ops[2].OpType)
	require.Equal(t, 1, *ops[2].Rows)
}

func TestExplainAnalyzeReport_EdgeExpandGetsExpansionActuals(t *testing.T) {
	tmpDir := t.TempDir()
	t.Cleanup(func() { _ = storage.RunProjectTestTeardown(storage.TempProjectTeardown(tmpDir, nil)) })
	t.Setenv("ZQK_PROJECT_ROOT", "")
	t.Setenv("ZQK_TEST_ROOT", tmpDir)

	cmd := NewQueryCmd()
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetArgs([]string{
		"--explain-analyze",
		`MATCH (b:backlog_item {id: "BLI-CLI-001"})-[:criteria_refs]->(c:criteria) RETURN b.id AS bli, c.id AS crit;`,
	})
	require.NoError(t, cmd.Execute())

	start := bytes.Index(buf.Bytes(), []byte("{"))
	require.GreaterOrEqual(t, start, 0)
	var report ExplainAnalyzeReport
	require.NoError(t, json.Unmarshal(buf.Bytes()[start:], &report))
	require.Equal(t, traversal.OpEdgeExpand, traversal.PlanScanRoot(report.Plan).Type)
	require.Equal(t, "EdgeExpand", report.Operators[1].OpType)
	require.NotNil(t, report.Operators[1].Rows)
	require.NotNil(t, report.Operators[1].ElapsedMs)
	require.GreaterOrEqual(t, *report.Operators[1].Rows, report.RowsReturned)
}

func TestExplainAnalyzeReport_StreamHeaderEdgeExpandCarriesExpansionActuals(t *testing.T) {
	tmpDir := t.TempDir()
	t.Cleanup(func() { _ = storage.RunProjectTestTeardown(storage.TempProjectTeardown(tmpDir, nil)) })
	t.Setenv("ZQK_PROJECT_ROOT", "")
	t.Setenv("ZQK_TEST_ROOT", tmpDir)

	cmd := NewQueryCmd()
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetArgs([]string{
		"--explain-analyze",
		"--format", "stream",
		`MATCH (b:backlog_item {id: "BLI-CLI-001"})-[:criteria_refs]->(c:criteria) RETURN b.id AS bli, c.id AS crit LIMIT 1;`,
	})
	require.NoError(t, cmd.Execute())

	var header map[string]any
	require.NoError(t, json.Unmarshal(bytes.Split(buf.Bytes(), []byte("\n"))[0], &header))
	require.Equal(t, "header", header["frame_type"])
	opsRaw, ok := header["operators"].([]any)
	require.True(t, ok)
	require.NotEmpty(t, opsRaw)
	var expand map[string]any
	for _, raw := range opsRaw {
		op, ok := raw.(map[string]any)
		require.True(t, ok)
		if op["op_type"] == "EdgeExpand" {
			expand = op
			break
		}
	}
	require.NotNil(t, expand, "stream header must include EdgeExpand operator actuals")
	require.Contains(t, expand, "rows")
	require.Contains(t, expand, "elapsed_ms")
}
