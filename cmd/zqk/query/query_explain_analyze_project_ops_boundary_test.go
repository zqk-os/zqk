package query

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// Fail-closed boundaries for Project output actuals
// (BLI-1797608439868491000-aedaa7d5 / CRIT-1797608439868491000-f82b8db9).

func TestProjectOps_MissingMetricsOmitProjectRows(t *testing.T) {
	t.Parallel()
	plan := &traversal.PhysicalPlan{
		Root: &traversal.PhysicalOperator{
			Type:     traversal.OpProject,
			Children: []*traversal.PhysicalOperator{{Type: traversal.OpKindScan}},
		},
		ProjectMetricsSet: false,
		SeedInspections:   6,
		SeedMetricsSet:    true,
	}
	ops := collectOperatorActuals(plan, 4, 1.0)
	require.Equal(t, "Project", ops[0].OpType)
	require.Nil(t, ops[0].Rows, "Project without recorded metrics must omit rows")
	require.Nil(t, ops[0].ElapsedMs)
	require.Equal(t, "KindScan", ops[1].OpType)
	require.NotNil(t, ops[1].Rows, "seed actuals remain when Project metrics are missing")
	require.Equal(t, 6, *ops[1].Rows)
}

func TestProjectOps_ChildProjectOmitsWithoutFabrication(t *testing.T) {
	t.Parallel()
	seed := &traversal.PhysicalOperator{Type: traversal.OpKindScan}
	plan := &traversal.PhysicalPlan{
		Root: &traversal.PhysicalOperator{
			Type: traversal.OpEdgeExpand,
			Children: []*traversal.PhysicalOperator{
				seed,
				{Type: traversal.OpProject},
			},
		},
		ProjectOutput:     9,
		ProjectElapsedMs:  0.4,
		ProjectMetricsSet: true,
	}
	ops := collectOperatorActuals(plan, 2, 0.75)
	require.Equal(t, "Project", ops[2].OpType)
	require.Nil(t, ops[2].Rows, "non-root Project must omit even when metrics are set")
	require.Nil(t, ops[2].ElapsedMs)
}

func TestProjectOps_RecordedZeroProjectOutputSerializes(t *testing.T) {
	t.Parallel()
	plan := &traversal.PhysicalPlan{
		Root: &traversal.PhysicalOperator{
			Type:     traversal.OpProject,
			Children: []*traversal.PhysicalOperator{{Type: traversal.OpKindScan}},
		},
		ProjectOutput:     0,
		ProjectElapsedMs:  0.02,
		ProjectMetricsSet: true,
	}
	ops := collectOperatorActuals(plan, 0, 1.0)
	require.NotNil(t, ops[0].Rows)
	require.Equal(t, 0, *ops[0].Rows)
	data, err := json.Marshal(ops[0])
	require.NoError(t, err)
	var raw map[string]any
	require.NoError(t, json.Unmarshal(data, &raw))
	_, hasRows := raw["rows"]
	require.True(t, hasRows, "recorded zero Project output must serialize rows:0")
}

func TestProjectOps_FilterAndSeedSurviveIndependentProjectMetrics(t *testing.T) {
	t.Parallel()
	seed := &traversal.PhysicalOperator{Type: traversal.OpKindScan}
	plan := &traversal.PhysicalPlan{
		Root: &traversal.PhysicalOperator{
			Type: traversal.OpProject,
			Children: []*traversal.PhysicalOperator{{
				Type:     traversal.OpFilter,
				Children: []*traversal.PhysicalOperator{seed},
			}},
		},
		ProjectOutput:     1,
		ProjectElapsedMs:  0.2,
		ProjectMetricsSet: true,
		FilterOutput:      3,
		FilterElapsedMs:   0.15,
		FilterMetricsSet:  true,
		SeedInspections:   10,
		SeedMetricsSet:    true,
	}
	report := newExplainAnalyzeReport(plan, 1, 3.0)
	require.Equal(t, 1, report.RowsReturned)
	require.Equal(t, "Project", report.Operators[0].OpType)
	require.Equal(t, 1, *report.Operators[0].Rows)
	require.Equal(t, "Filter", report.Operators[1].OpType)
	require.Equal(t, 3, *report.Operators[1].Rows, "Filter keeps residual binding counts under Project")
	require.Equal(t, "KindScan", report.Operators[2].OpType)
	require.Equal(t, 10, *report.Operators[2].Rows, "seed inspections remain independent of Project output")
}

func TestProjectOps_StreamHeaderProjectCarriesOutputActuals(t *testing.T) {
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
		`MATCH (b:backlog_item) RETURN b.id LIMIT 1;`,
	})
	require.NoError(t, cmd.Execute())

	var header map[string]any
	require.NoError(t, json.Unmarshal(bytes.Split(buf.Bytes(), []byte("\n"))[0], &header))
	require.Equal(t, "header", header["frame_type"])
	opsRaw, ok := header["operators"].([]any)
	require.True(t, ok)
	require.NotEmpty(t, opsRaw)
	first := opsRaw[0].(map[string]any)
	require.Equal(t, "Project", first["op_type"])
	require.Contains(t, first, "rows")
	require.Contains(t, first, "elapsed_ms")
	require.Equal(t, header["rows_returned"], first["rows"])
}
