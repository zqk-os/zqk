package query

import (
	"bytes"
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
	"gopkg.in/yaml.v3"
)

// YAML --explain/--explain-analyze must match JSON public keys and omit
// PhysicalPlan runtime counters (BLI-1797625233414601500-0289a162).

func executeYAMLPlan(t *testing.T, query string) (*traversal.PhysicalPlan, int) {
	t.Helper()
	idx := traversal.NewGraphIndex()
	idx.AddNode("BLI-Y1", "backlog_item", map[string]any{"id": "BLI-Y1", "status": "active"})
	idx.AddNode("BLI-Y2", "backlog_item", map[string]any{"id": "BLI-Y2", "status": "planned"})
	ast, err := traversal.ParseZPARQL(query)
	require.NoError(t, err)
	res, plan, err := ExecuteIndexedQuery(context.Background(), idx, ast)
	require.NoError(t, err)
	require.True(t, plan.SeedMetricsSet)
	return plan, len(res.Rows)
}

func yamlMap(t *testing.T, raw []byte) map[string]any {
	t.Helper()
	var out map[string]any
	require.NoError(t, yaml.Unmarshal(raw, &out))
	return out
}

func TestWriteExplainAnalyze_YAMLOmitsRuntimeMetricsAndUsesJSONKeys(t *testing.T) {
	plan, rows := executeYAMLPlan(t, `MATCH (b:backlog_item) RETURN b.id;`)
	var buf bytes.Buffer
	require.NoError(t, writeExplainAnalyze(&buf, plan, rows, 1.25, "yaml"))
	doc := yamlMap(t, buf.Bytes())

	require.Contains(t, doc, "rows_returned")
	require.Contains(t, doc, "elapsed_ms")
	require.Contains(t, doc, "operators")
	require.NotContains(t, doc, "rowsreturned")
	require.NotContains(t, doc, "elapsedms")

	planDoc, ok := doc["plan"].(map[string]any)
	require.True(t, ok)
	require.Contains(t, planDoc, "index_seek_used")
	require.Contains(t, planDoc, "pushdown_done")
	require.Contains(t, planDoc, "total_cost")
	require.NotContains(t, planDoc, "indexseekused")
	require.NotContains(t, planDoc, "seedinspections")
	require.NotContains(t, planDoc, "seedmetricsset")
	require.NotContains(t, planDoc, "projectoutput")
	require.NotContains(t, planDoc, "distinctmetricsset")

	ops, ok := doc["operators"].([]any)
	require.True(t, ok)
	require.NotEmpty(t, ops)
	op0, ok := ops[0].(map[string]any)
	require.True(t, ok)
	require.Contains(t, op0, "op_type")
	require.Contains(t, op0, "id")
	require.NotContains(t, op0, "optype")
}

func TestWriteExplainAnalyze_JSONStillOmitsRuntimeMetrics(t *testing.T) {
	plan, rows := executeYAMLPlan(t, `MATCH (b:backlog_item) RETURN b.id;`)
	var buf bytes.Buffer
	require.NoError(t, writeExplainAnalyze(&buf, plan, rows, 1.25, "json"))
	raw := buf.String()
	require.Contains(t, raw, `"index_seek_used"`)
	require.Contains(t, raw, `"op_type"`)
	require.NotContains(t, raw, `"seedinspections"`)
	require.NotContains(t, raw, `"SeedInspections"`)
	require.NotContains(t, raw, `"projectmetricsset"`)
}

func TestWriteExplainPlan_YAMLOmitsRuntimeMetricsAfterExecution(t *testing.T) {
	plan, rows := executeYAMLPlan(t, `MATCH (b:backlog_item) RETURN b.id;`)
	require.GreaterOrEqual(t, rows, 0)
	var buf bytes.Buffer
	require.NoError(t, writeExplainPlan(&buf, plan, "yaml"))
	doc := yamlMap(t, buf.Bytes())
	require.Contains(t, doc, "index_seek_used")
	require.Contains(t, doc, "pushdown_done")
	require.Contains(t, doc, "total_cost")
	require.NotContains(t, doc, "seedinspections")
	require.NotContains(t, doc, "filterinput")
	require.NotContains(t, doc, "projectmetricsset")
	root, ok := doc["root"].(map[string]any)
	require.True(t, ok)
	require.Contains(t, root, "cost_estimate")
	require.NotContains(t, root, "costestimate")
	require.NotContains(t, root, "targetkind")
}
