package query

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/traversal"
)

func TestExplainAnalyzeReport_SeedOperatorGetsMeasuredActuals(t *testing.T) {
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
	require.NotNil(t, report.Plan)
	require.NotNil(t, report.Plan.Root)
	require.Equal(t, traversal.OpProject, report.Plan.Root.Type)
	require.Equal(t, traversal.OpKindScan, traversal.PlanScanRoot(report.Plan).Type)

	require.NotEmpty(t, report.Operators, "explain-analyze must project operators")
	require.Equal(t, string(traversal.OpProject), report.Operators[0].OpType)
	require.NotNil(t, report.Operators[0].Rows, "Project root must receive measured rows")
	var seed *OperatorActual
	for i := range report.Operators {
		if report.Operators[i].OpType == string(traversal.OpKindScan) {
			seed = &report.Operators[i]
		}
	}
	require.NotNil(t, seed)
	require.NotNil(t, seed.Rows, "seed KindScan must receive measured rows")
	require.NotNil(t, seed.ElapsedMs, "seed KindScan must receive measured elapsed_ms")
	require.GreaterOrEqual(t, *seed.Rows, report.RowsReturned,
		"seed inspections cover at least the returned rows (may exceed after filters/projection)")

	var raw map[string]any
	require.NoError(t, json.Unmarshal(buf.Bytes()[start:], &raw))
	opsRaw, ok := raw["operators"].([]any)
	require.True(t, ok)
	first, ok := opsRaw[0].(map[string]any)
	require.True(t, ok)
	require.Contains(t, first, "rows")
	require.Contains(t, first, "elapsed_ms")
}

func TestOperatorActual_OmitemptyWhenAttributionMissing(t *testing.T) {
	op := OperatorActual{OpType: string(traversal.OpKindScan), ID: "0"}
	data, err := json.Marshal(op)
	require.NoError(t, err)
	var raw map[string]any
	require.NoError(t, json.Unmarshal(data, &raw))
	require.Equal(t, string(traversal.OpKindScan), raw["op_type"])
	require.Equal(t, "0", raw["id"])
	_, hasRows := raw["rows"]
	_, hasElapsed := raw["elapsed_ms"]
	require.False(t, hasRows)
	require.False(t, hasElapsed)
}

func TestCollectOperatorActuals_AttributesSeedAndEdgeExpandRoot(t *testing.T) {
	seed := &traversal.PhysicalOperator{Type: traversal.OpKindScan}
	plan := &traversal.PhysicalPlan{
		Root: &traversal.PhysicalOperator{
			Type: traversal.OpEdgeExpand,
			Children: []*traversal.PhysicalOperator{
				seed,
				{Type: traversal.OpFilter},
			},
		},
		ExpandOutput:     3,
		ExpandElapsedMs:  1.5,
		ExpandMetricsSet: true,
	}
	ops := collectOperatorActuals(plan, 3, 1.5)
	require.Len(t, ops, 3)
	require.Equal(t, "EdgeExpand", ops[0].OpType)
	require.NotNil(t, ops[0].Rows, "EdgeExpand root must receive measured rows")
	require.NotNil(t, ops[0].ElapsedMs, "EdgeExpand root must receive measured elapsed_ms")
	require.Equal(t, 3, *ops[0].Rows)
	require.Equal(t, 1.5, *ops[0].ElapsedMs)
	require.Equal(t, "KindScan", ops[1].OpType)
	require.NotNil(t, ops[1].Rows)
	require.NotNil(t, ops[1].ElapsedMs)
	require.Equal(t, 3, *ops[1].Rows)
	require.Equal(t, 1.5, *ops[1].ElapsedMs)
	require.Equal(t, "Filter", ops[2].OpType)
	require.Nil(t, ops[2].Rows, "non-root Filter remains structure-only without intermediate counters")
	require.Nil(t, ops[2].ElapsedMs)
}

func TestCollectOperatorActuals_AttributesFilterRoot(t *testing.T) {
	seed := &traversal.PhysicalOperator{Type: traversal.OpIndexSeek}
	plan := &traversal.PhysicalPlan{
		Root: &traversal.PhysicalOperator{
			Type:     traversal.OpFilter,
			Children: []*traversal.PhysicalOperator{seed},
		},
	}
	ops := collectOperatorActuals(plan, 7, 0.25)
	require.Len(t, ops, 2)
	require.Equal(t, "Filter", ops[0].OpType)
	require.NotNil(t, ops[0].Rows)
	require.NotNil(t, ops[0].ElapsedMs)
	require.Equal(t, 7, *ops[0].Rows)
	require.Equal(t, 0.25, *ops[0].ElapsedMs)
	require.Equal(t, "IndexSeek", ops[1].OpType)
	require.NotNil(t, ops[1].Rows, "SeedOperator walks through residual Filter")
	require.NotNil(t, ops[1].ElapsedMs)
	require.Equal(t, 7, *ops[1].Rows)
}

func TestCollectOperatorActuals_WalksPlanTreeWithoutSeedAttribution(t *testing.T) {
	plan := &traversal.PhysicalPlan{
		Root: &traversal.PhysicalOperator{
			Type: traversal.OpProject,
			Children: []*traversal.PhysicalOperator{
				{Type: traversal.OpFilter, Children: []*traversal.PhysicalOperator{
					{Type: traversal.OpKindScan},
				}},
			},
		},
	}
	ops := collectOperatorActuals(plan, 9, 2.0)
	require.Len(t, ops, 3)
	require.Equal(t, []string{"Project", "Filter", "KindScan"}, []string{ops[0].OpType, ops[1].OpType, ops[2].OpType})
	require.Nil(t, ops[0].Rows, "Project omits without recorded projection metrics")
	require.NotNil(t, ops[1].Rows, "Filter under Project is attributable")
	require.NotNil(t, ops[2].Rows, "SeedOperator unwraps Project/Filter")
}
