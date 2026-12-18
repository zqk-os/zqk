package query

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// Fail-closed YAML explain boundaries
// (BLI-1797625233414602000-e2f12079 / CRIT-1797625233414602000-1fe47438).

func yamlExplainAnalyzeDoc(t *testing.T, plan *traversal.PhysicalPlan, rows int, format string) map[string]any {
	t.Helper()
	var buf bytes.Buffer
	require.NoError(t, writeExplainAnalyze(&buf, plan, rows, 1.25, format))
	return yamlMap(t, buf.Bytes())
}

func TestYAMLOmit_RecordedDistinctMetricsStayHidden(t *testing.T) {
	plan, rows := executeYAMLPlan(t, `MATCH (b:backlog_item) RETURN DISTINCT b.status;`)
	require.True(t, plan.DistinctMetricsSet)
	doc := yamlExplainAnalyzeDoc(t, plan, rows, "yml")
	planDoc, ok := doc["plan"].(map[string]any)
	require.True(t, ok)
	require.NotContains(t, planDoc, "distinctoutput")
	require.NotContains(t, planDoc, "distinctmetricsset")
	require.Contains(t, planDoc, "index_seek_used")
}

func TestYAMLOmit_UnattributedOperatorStillOmitsRows(t *testing.T) {
	plan := &traversal.PhysicalPlan{
		Root: &traversal.PhysicalOperator{
			Type: traversal.OpProject,
			Children: []*traversal.PhysicalOperator{{
				Type: traversal.OpKindScan,
			}},
		},
		ProjectMetricsSet: false,
		SeedMetricsSet:    false,
	}
	doc := yamlExplainAnalyzeDoc(t, plan, 0, "yaml")
	ops, ok := doc["operators"].([]any)
	require.True(t, ok)
	require.GreaterOrEqual(t, len(ops), 2)
	project, ok := ops[0].(map[string]any)
	require.True(t, ok)
	require.Equal(t, "Project", project["op_type"])
	require.NotContains(t, project, "rows")
	require.NotContains(t, project, "elapsed_ms")
	seed, ok := ops[1].(map[string]any)
	require.True(t, ok)
	require.Equal(t, "KindScan", seed["op_type"])
	require.NotContains(t, seed, "rows")
}

func TestYAMLOmit_JSONPlanKeysUnchanged(t *testing.T) {
	plan, rows := executeYAMLPlan(t, `MATCH (b:backlog_item) WHERE b.status = "active" RETURN b.id;`)
	require.True(t, plan.FilterMetricsSet)
	var buf bytes.Buffer
	require.NoError(t, writeExplainAnalyze(&buf, plan, rows, 1.25, "json"))
	raw := buf.String()
	require.Contains(t, raw, `"pushdown_done"`)
	require.Contains(t, raw, `"elapsed_ms"`)
	require.NotContains(t, raw, `"FilterInput"`)
	require.NotContains(t, raw, `"filterinput"`)
}

func TestYAMLOmit_UnsupportedFormatFailsClosed(t *testing.T) {
	plan, rows := executeYAMLPlan(t, `MATCH (b:backlog_item) RETURN b.id;`)
	var buf bytes.Buffer
	err := writeExplainAnalyze(&buf, plan, rows, 1.25, "visual")
	require.Error(t, err)
	require.Contains(t, err.Error(), "unsupported --explain-analyze format")
	require.Empty(t, buf.String())
}
