package query

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// Fail-closed boundaries for Filter binding actuals
// (BLI-1797607375304445000-51e4b214 / CRIT-1797607375304445000-b111d6a4).

func TestFilterOps_QueriesWithoutWhereOmitFilterOperator(t *testing.T) {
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
	require.Equal(t, traversal.OpKindScan, traversal.PlanScanRoot(report.Plan).Type)
	for _, op := range report.Operators {
		require.NotEqual(t, "Filter", op.OpType)
	}
}

func TestFilterOps_ChildFilterWithoutMetricsOmitsRows(t *testing.T) {
	t.Parallel()
	seed := &traversal.PhysicalOperator{Type: traversal.OpKindScan}
	plan := &traversal.PhysicalPlan{
		Root: &traversal.PhysicalOperator{
			Type: traversal.OpEdgeExpand,
			Children: []*traversal.PhysicalOperator{
				seed,
				{Type: traversal.OpFilter},
			},
		},
		FilterMetricsSet: false,
	}
	ops := collectOperatorActuals(plan, 2, 0.5)
	require.Equal(t, "Filter", ops[2].OpType)
	require.Nil(t, ops[2].Rows, "non-root Filter without recorded metrics must omit rows")
	require.Nil(t, ops[2].ElapsedMs)
}

func TestFilterOps_RecordedZeroFilterOutputSerializes(t *testing.T) {
	t.Parallel()
	plan := &traversal.PhysicalPlan{
		Root: &traversal.PhysicalOperator{
			Type:     traversal.OpFilter,
			Children: []*traversal.PhysicalOperator{{Type: traversal.OpKindScan}},
		},
		FilterOutput:     0,
		FilterElapsedMs:  0.01,
		FilterMetricsSet: true,
	}
	ops := collectOperatorActuals(plan, 0, 1.0)
	require.NotNil(t, ops[0].Rows)
	require.Equal(t, 0, *ops[0].Rows)
	data, err := json.Marshal(ops[0])
	require.NoError(t, err)
	var raw map[string]any
	require.NoError(t, json.Unmarshal(data, &raw))
	_, hasRows := raw["rows"]
	require.True(t, hasRows, "recorded zero Filter output must serialize rows:0")
}

func TestFilterOps_SeedAndRootSurviveIndependentFilterMetrics(t *testing.T) {
	t.Parallel()
	seed := &traversal.PhysicalOperator{Type: traversal.OpKindScan}
	plan := &traversal.PhysicalPlan{
		Root: &traversal.PhysicalOperator{
			Type: traversal.OpFilter,
			Children: []*traversal.PhysicalOperator{{
				Type:     traversal.OpEdgeExpand,
				Children: []*traversal.PhysicalOperator{seed},
			}},
		},
		FilterOutput:     1,
		FilterElapsedMs:  0.2,
		FilterMetricsSet: true,
		SeedCandidates:   4,
		SeedInspections:  40,
		SeedMetricsSet:   true,
	}
	report := newExplainAnalyzeReport(plan, 9, 3.0)
	require.Equal(t, 9, report.RowsReturned)
	require.Equal(t, "Filter", report.Operators[0].OpType)
	require.Equal(t, 1, *report.Operators[0].Rows)
	require.Equal(t, "EdgeExpand", report.Operators[1].OpType)
	require.Nil(t, report.Operators[1].Rows, "EdgeExpand omits without recorded expansion metrics")
	require.Equal(t, "KindScan", report.Operators[2].OpType)
	require.Equal(t, 4, *report.Operators[2].Rows, "seed uses candidates when scan tree is EdgeExpand")
}
