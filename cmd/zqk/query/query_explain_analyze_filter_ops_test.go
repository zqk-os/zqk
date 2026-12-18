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

func TestPlanAST_WrapsResidualWhereAsFilter(t *testing.T) {
	t.Parallel()
	idx := traversal.NewGraphIndex()
	idx.AddNode("BLI-F1", "backlog_item", map[string]any{"id": "BLI-F1", "status": "active"})
	ast, err := traversal.ParseZPARQL(`MATCH (b:backlog_item) WHERE b.status = "active" RETURN b.id;`)
	require.NoError(t, err)
	plan, err := traversal.NewQueryPlanner(idx).PlanAST(ast)
	require.NoError(t, err)
	require.Equal(t, traversal.OpProject, plan.Root.Type)
	require.Equal(t, traversal.OpFilter, plan.Root.Children[0].Type)
	require.Equal(t, traversal.OpKindScan, traversal.PlanScanRoot(plan).Type)
	require.Equal(t, traversal.OpKindScan, traversal.SeedOperator(plan).Type)
}

func TestExecuteIndexedQuery_RecordsFilterBindingMetrics(t *testing.T) {
	idx := traversal.NewGraphIndex()
	idx.AddNode("BLI-F1", "backlog_item", map[string]any{"id": "BLI-F1", "status": "active"})
	idx.AddNode("BLI-F2", "backlog_item", map[string]any{"id": "BLI-F2", "status": "done"})
	ast, err := traversal.ParseZPARQL(`MATCH (b:backlog_item) WHERE b.status = "active" RETURN b.id;`)
	require.NoError(t, err)
	res, plan, err := ExecuteIndexedQuery(context.Background(), idx, ast)
	require.NoError(t, err)
	require.NotNil(t, res)
	require.True(t, plan.FilterMetricsSet)
	require.GreaterOrEqual(t, plan.FilterInput, plan.FilterOutput)
	require.Equal(t, len(res.Rows), plan.FilterOutput)

	ops := collectOperatorActuals(plan, len(res.Rows), 1.0)
	require.Equal(t, "Project", ops[0].OpType)
	require.Equal(t, "Filter", ops[1].OpType)
	require.NotNil(t, ops[1].Rows)
	require.Equal(t, plan.FilterOutput, *ops[1].Rows)
	require.NotNil(t, ops[1].ElapsedMs)
}

func TestExplainAnalyzeReport_WhereQueryAttributesFilterRows(t *testing.T) {
	tmpDir := t.TempDir()
	t.Cleanup(func() { _ = storage.RunProjectTestTeardown(storage.TempProjectTeardown(tmpDir, nil)) })
	t.Setenv("ZQK_PROJECT_ROOT", "")
	t.Setenv("ZQK_TEST_ROOT", tmpDir)

	cmd := NewQueryCmd()
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetArgs([]string{
		"--explain-analyze",
		`MATCH (b:backlog_item) WHERE b.status = "active" RETURN b.id;`,
	})
	require.NoError(t, cmd.Execute())

	start := bytes.Index(buf.Bytes(), []byte("{"))
	require.GreaterOrEqual(t, start, 0)
	var report ExplainAnalyzeReport
	require.NoError(t, json.Unmarshal(buf.Bytes()[start:], &report))
	require.Equal(t, traversal.OpProject, report.Plan.Root.Type)
	require.Equal(t, "Project", report.Operators[0].OpType)
	require.Equal(t, "Filter", report.Operators[1].OpType)
	require.NotNil(t, report.Operators[1].Rows, "Filter must carry measured residual binding rows")
	require.NotNil(t, report.Operators[1].ElapsedMs)

	var seedRows *int
	for _, op := range report.Operators {
		if op.OpType == string(traversal.OpKindScan) || op.OpType == string(traversal.OpIndexSeek) {
			seedRows = op.Rows
		}
	}
	require.NotNil(t, seedRows)
}

func TestCollectOperatorActuals_FilterUsesBindingCountsWhenSet(t *testing.T) {
	t.Parallel()
	seed := &traversal.PhysicalOperator{Type: traversal.OpKindScan}
	plan := &traversal.PhysicalPlan{
		Root: &traversal.PhysicalOperator{
			Type:     traversal.OpFilter,
			Children: []*traversal.PhysicalOperator{seed},
		},
		FilterInput:      8,
		FilterOutput:     3,
		FilterElapsedMs:  0.4,
		FilterMetricsSet: true,
		SeedInspections:  10,
		SeedMetricsSet:   true,
	}
	ops := collectOperatorActuals(plan, 2, 1.25)
	require.Equal(t, "Filter", ops[0].OpType)
	require.Equal(t, 3, *ops[0].Rows)
	require.Equal(t, 0.4, *ops[0].ElapsedMs)
	require.Equal(t, "KindScan", ops[1].OpType)
	require.Equal(t, 10, *ops[1].Rows)
}
