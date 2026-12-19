package query

import (
	"bytes"
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
	"gopkg.in/yaml.v3"
)

// Fail-closed plan-only --explain boundaries
// (BLI-1797625527583980000-5a80a3fd / CRIT-1797625527583980000-ef8c1db5).

func TestPlanIndexedQuery_NilASTFailsClosed(t *testing.T) {
	plan, err := PlanIndexedQuery(traversal.NewGraphIndex(), nil)
	require.Error(t, err)
	require.Nil(t, plan)
	require.Contains(t, err.Error(), "query planning failed")
}

func TestPlanIndexedQuery_NilIndexStillPlans(t *testing.T) {
	ast, err := traversal.ParseZPARQL(`MATCH (b:backlog_item) RETURN b.id;`)
	require.NoError(t, err)
	plan, err := PlanIndexedQuery(nil, ast)
	require.NoError(t, err)
	require.NotNil(t, plan)
	require.False(t, plan.SeedMetricsSet)
}

func TestWriteExplainPlan_YAMLPlanOnlyOmitsRuntimeMetrics(t *testing.T) {
	idx := traversal.NewGraphIndex()
	idx.AddNode("BLI-P3", "backlog_item", map[string]any{"id": "BLI-P3"})
	ast, err := traversal.ParseZPARQL(`MATCH (b:backlog_item) RETURN b.id;`)
	require.NoError(t, err)
	plan, err := PlanIndexedQuery(idx, ast)
	require.NoError(t, err)

	var buf bytes.Buffer
	require.NoError(t, writeExplainPlan(&buf, plan, "yaml"))
	var doc map[string]any
	require.NoError(t, yaml.Unmarshal(buf.Bytes(), &doc))
	require.Contains(t, doc, "index_seek_used")
	require.NotContains(t, doc, "seedinspections")
	require.NotContains(t, doc, "seedmetricsset")
}

func TestExecuteIndexedQuery_AnalyzePathStillRecordsMetrics(t *testing.T) {
	idx := traversal.NewGraphIndex()
	idx.AddNode("BLI-P4", "backlog_item", map[string]any{"id": "BLI-P4"})
	ast, err := traversal.ParseZPARQL(`MATCH (b:backlog_item) RETURN b.id;`)
	require.NoError(t, err)
	res, plan, err := ExecuteIndexedQuery(context.Background(), idx, ast)
	require.NoError(t, err)
	require.Equal(t, 1, len(res.Rows))
	require.True(t, plan.SeedMetricsSet)
	require.True(t, plan.ProjectMetricsSet)
}
