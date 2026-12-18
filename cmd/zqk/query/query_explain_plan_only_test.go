package query

import (
	"bytes"
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// Batch --explain must plan without executing (BLI-1797625527583979500-c2fa93b3).

func TestPlanIndexedQuery_OmitsRuntimeMetricsWithoutExecution(t *testing.T) {
	idx := traversal.NewGraphIndex()
	idx.AddNode("BLI-P1", "backlog_item", map[string]any{"id": "BLI-P1", "status": "active"})
	ast, err := traversal.ParseZPARQL(`MATCH (b:backlog_item) RETURN b.id;`)
	require.NoError(t, err)

	plan, err := PlanIndexedQuery(idx, ast)
	require.NoError(t, err)
	require.NotNil(t, plan)
	require.Equal(t, traversal.OpProject, plan.Root.Type)
	require.False(t, plan.SeedMetricsSet, "plan-only projection must not record seed execution metrics")
	require.False(t, plan.ProjectMetricsSet, "plan-only projection must not record projection execution metrics")

	executed, executedPlan, err := ExecuteIndexedQuery(context.Background(), idx, ast)
	require.NoError(t, err)
	require.NotNil(t, executed)
	require.True(t, executedPlan.SeedMetricsSet, "explain-analyze execution still records seed metrics")
}

func TestWriteExplainPlan_PlanOnlyJSONOmitsAnalyzeStats(t *testing.T) {
	idx := traversal.NewGraphIndex()
	idx.AddNode("BLI-P2", "backlog_item", map[string]any{"id": "BLI-P2"})
	ast, err := traversal.ParseZPARQL(`MATCH (b:backlog_item) RETURN b.id;`)
	require.NoError(t, err)
	plan, err := PlanIndexedQuery(idx, ast)
	require.NoError(t, err)

	var buf bytes.Buffer
	require.NoError(t, writeExplainPlan(&buf, plan, "json"))
	raw := buf.String()
	require.Contains(t, raw, `"index_seek_used"`)
	require.Contains(t, raw, `"pushdown_done"`)
	require.NotContains(t, raw, `"rows_returned"`)
	require.NotContains(t, raw, `"elapsed_ms"`)
}
