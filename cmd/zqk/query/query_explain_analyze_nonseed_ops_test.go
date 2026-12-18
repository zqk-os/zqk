package query

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/traversal"
)

func TestExplainAnalyzeReport_EdgeExpandRootGetsMeasuredActuals(t *testing.T) {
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
	require.NotNil(t, report.Plan)
	require.Equal(t, traversal.OpProject, report.Plan.Root.Type)
	require.Equal(t, traversal.OpEdgeExpand, traversal.PlanScanRoot(report.Plan).Type)
	require.NotEmpty(t, report.Operators)
	require.Equal(t, "Project", report.Operators[0].OpType)
	require.Equal(t, "EdgeExpand", report.Operators[1].OpType)
	require.NotNil(t, report.Operators[1].Rows, "EdgeExpand scan must receive measured rows")
	require.NotNil(t, report.Operators[1].ElapsedMs)
	require.Equal(t, report.RowsReturned, *report.Operators[1].Rows)
	require.Equal(t, report.ElapsedMs, *report.Operators[1].ElapsedMs)

	seedAttributed := false
	for _, op := range report.Operators[1:] {
		if op.OpType == string(traversal.OpIndexSeek) || op.OpType == string(traversal.OpKindScan) {
			require.NotNil(t, op.Rows)
			require.NotNil(t, op.ElapsedMs)
			seedAttributed = true
			continue
		}
		if op.OpType == string(traversal.OpEdgeExpand) || op.OpType == string(traversal.OpProject) {
			require.NotNil(t, op.Rows)
			continue
		}
		require.Nil(t, op.Rows, "non-instrumentable child %s omits rows", op.OpType)
		require.Nil(t, op.ElapsedMs)
	}
	require.True(t, seedAttributed, "seed under EdgeExpand must still receive measured actuals")
}
