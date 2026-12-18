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

func TestPlanAST_WrapsReturnAsProject(t *testing.T) {
	t.Parallel()
	idx := traversal.NewGraphIndex()
	idx.AddNode("BLI-P1", "backlog_item", map[string]any{"id": "BLI-P1"})
	ast, err := traversal.ParseZPARQL(`MATCH (b:backlog_item) RETURN b.id;`)
	require.NoError(t, err)
	plan, err := traversal.NewQueryPlanner(idx).PlanAST(ast)
	require.NoError(t, err)
	require.Equal(t, traversal.OpProject, plan.Root.Type)
	require.Equal(t, traversal.OpKindScan, traversal.PlanScanRoot(plan).Type)
}

func TestExecuteIndexedQuery_RecordsProjectOutputMetrics(t *testing.T) {
	idx := traversal.NewGraphIndex()
	idx.AddNode("BLI-P1", "backlog_item", map[string]any{"id": "BLI-P1"})
	idx.AddNode("BLI-P2", "backlog_item", map[string]any{"id": "BLI-P2"})
	ast, err := traversal.ParseZPARQL(`MATCH (b:backlog_item) RETURN b.id LIMIT 1;`)
	require.NoError(t, err)
	res, plan, err := ExecuteIndexedQuery(context.Background(), idx, ast)
	require.NoError(t, err)
	require.True(t, plan.ProjectMetricsSet)
	require.Equal(t, len(res.Rows), plan.ProjectOutput)
	require.Equal(t, 1, plan.ProjectOutput)

	ops := collectOperatorActuals(plan, len(res.Rows), 1.0)
	require.Equal(t, "Project", ops[0].OpType)
	require.NotNil(t, ops[0].Rows)
	require.Equal(t, plan.ProjectOutput, *ops[0].Rows)
	require.NotNil(t, ops[0].ElapsedMs)
}

func TestCollectOperatorActuals_ProjectUsesOutputCountsWhenSet(t *testing.T) {
	t.Parallel()
	plan := &traversal.PhysicalPlan{
		Root: &traversal.PhysicalOperator{
			Type:     traversal.OpProject,
			Children: []*traversal.PhysicalOperator{{Type: traversal.OpKindScan}},
		},
		ProjectOutput:     1,
		ProjectElapsedMs:  0.3,
		ProjectMetricsSet: true,
		SeedInspections:   8,
		SeedMetricsSet:    true,
	}
	ops := collectOperatorActuals(plan, 4, 1.25)
	require.Equal(t, "Project", ops[0].OpType)
	require.Equal(t, 1, *ops[0].Rows)
	require.Equal(t, 0.3, *ops[0].ElapsedMs)
	require.Equal(t, "KindScan", ops[1].OpType)
	require.Equal(t, 8, *ops[1].Rows)
}

func TestExplainAnalyzeReport_ProjectRootGetsOutputActuals(t *testing.T) {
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
	require.Equal(t, traversal.OpProject, report.Plan.Root.Type)
	require.Equal(t, "Project", report.Operators[0].OpType)
	require.NotNil(t, report.Operators[0].Rows)
	require.NotNil(t, report.Operators[0].ElapsedMs)
}
