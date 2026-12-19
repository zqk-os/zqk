package query

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// Fail-closed boundaries for instrumentable non-seed operator actuals
// (BLI-1797605866687221000-1f7c3176 / CRIT-1797605866687221000-cd6c8b1c).

func TestNonSeedOps_ProjectRootStillOmitsAllOperatorActuals(t *testing.T) {
	t.Parallel()
	// Without recorded projection metrics, Project omits; scan/seed actuals remain.
	plan := &traversal.PhysicalPlan{
		Root: &traversal.PhysicalOperator{
			Type: traversal.OpProject,
			Children: []*traversal.PhysicalOperator{
				{Type: traversal.OpEdgeExpand, Children: []*traversal.PhysicalOperator{
					{Type: traversal.OpKindScan},
				}},
			},
		},
	}
	report := newExplainAnalyzeReport(plan, 5, 1.0)
	require.Equal(t, 5, report.RowsReturned)
	require.Equal(t, 1.0, report.ElapsedMs)
	require.Equal(t, "Project", report.Operators[0].OpType)
	require.Nil(t, report.Operators[0].Rows, "Project omits rows without recorded projection metrics")
	require.Nil(t, report.Operators[0].ElapsedMs)
	require.Equal(t, "EdgeExpand", report.Operators[1].OpType)
	require.Nil(t, report.Operators[1].Rows, "EdgeExpand omits without recorded expansion metrics")
	require.Equal(t, "KindScan", report.Operators[2].OpType)
	require.Nil(t, report.Operators[2].Rows, "SeedOperator omits without recorded seed metrics")
}

func TestNonSeedOps_ChildFilterOmitsWithoutFabrication(t *testing.T) {
	t.Parallel()
	seed := &traversal.PhysicalOperator{Type: traversal.OpKindScan}
	plan := &traversal.PhysicalPlan{
		Root: &traversal.PhysicalOperator{
			Type: traversal.OpEdgeExpand,
			Children: []*traversal.PhysicalOperator{
				seed,
				{Type: traversal.OpFilter},
				{Type: traversal.OpProject},
			},
		},
	}
	ops := collectOperatorActuals(plan, 2, 0.75)
	require.Equal(t, "EdgeExpand", ops[0].OpType)
	require.Nil(t, ops[0].Rows, "EdgeExpand omits without recorded expansion metrics")
	require.Equal(t, "KindScan", ops[1].OpType)
	require.Nil(t, ops[1].Rows, "SeedOperator omits without recorded seed metrics")
	require.Equal(t, "Filter", ops[2].OpType)
	require.Nil(t, ops[2].Rows)
	require.Nil(t, ops[2].ElapsedMs)
	require.Equal(t, "Project", ops[3].OpType)
	require.Nil(t, ops[3].Rows)
	require.Nil(t, ops[3].ElapsedMs)
}

func TestNonSeedOps_StreamHeaderEdgeExpandCarriesActuals(t *testing.T) {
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
		`MATCH (b:backlog_item {id: "BLI-CLI-001"})-[:criteria_refs]->(c:criteria) RETURN b.id AS bli, c.id AS crit;`,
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
	require.GreaterOrEqual(t, len(opsRaw), 2)
	expand := opsRaw[1].(map[string]any)
	require.Equal(t, "EdgeExpand", expand["op_type"])
	require.Contains(t, expand, "rows")
	require.Contains(t, expand, "elapsed_ms")
	require.Equal(t, header["rows_returned"], expand["rows"])
}
