package query

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// Fail-closed boundaries for measured SeedOperator attribution
// (BLI-1797605050397149000-142d7344 / CRIT-1797605050397149000-2f1a21a8).

func TestMeasuredOps_StreamHeaderNonSeedOmitsActuals(t *testing.T) {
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
		`MATCH (b:backlog_item) RETURN b.id;`,
	})
	require.NoError(t, cmd.Execute())

	var header map[string]any
	require.NoError(t, json.Unmarshal(bytes.Split(buf.Bytes(), []byte("\n"))[0], &header))
	require.Equal(t, "header", header["frame_type"])
	require.Contains(t, header, "rows_returned")
	require.Contains(t, header, "elapsed_ms")

	opsRaw, ok := header["operators"].([]any)
	require.True(t, ok)
	require.NotEmpty(t, opsRaw)

	seedCount := 0
	for i, entry := range opsRaw {
		op, ok := entry.(map[string]any)
		require.True(t, ok, "operators[%d]", i)
		_, hasRows := op["rows"]
		_, hasElapsed := op["elapsed_ms"]
		opType, _ := op["op_type"].(string)
		isSeed := opType == string(traversal.OpKindScan) || opType == string(traversal.OpIndexSeek)
		if isSeed {
			require.True(t, hasRows)
			require.True(t, hasElapsed)
			require.Equal(t, header["rows_returned"], op["rows"])
			require.Equal(t, header["elapsed_ms"], op["elapsed_ms"])
			seedCount++
			continue
		}
		require.False(t, hasRows, "non-seed %s must omit rows", opType)
		require.False(t, hasElapsed, "non-seed %s must omit elapsed_ms", opType)
	}
	require.Equal(t, 1, seedCount)
}

func TestMeasuredOps_IndexSeekSeedGetsMeasuredActuals(t *testing.T) {
	t.Parallel()
	seed := &traversal.PhysicalOperator{Type: traversal.OpIndexSeek}
	plan := &traversal.PhysicalPlan{
		Root: &traversal.PhysicalOperator{
			Type:     traversal.OpEdgeExpand,
			Children: []*traversal.PhysicalOperator{seed, {Type: traversal.OpFilter}},
		},
	}
	ops := collectOperatorActuals(plan, 12, 3.25)
	require.Len(t, ops, 3)
	require.Equal(t, "EdgeExpand", ops[0].OpType)
	require.NotNil(t, ops[0].Rows, "EdgeExpand root carries measured output actuals")
	require.NotNil(t, ops[0].ElapsedMs)
	require.Equal(t, 12, *ops[0].Rows)
	require.Equal(t, 3.25, *ops[0].ElapsedMs)
	require.Equal(t, "IndexSeek", ops[1].OpType)
	require.NotNil(t, ops[1].Rows)
	require.NotNil(t, ops[1].ElapsedMs)
	require.Equal(t, 12, *ops[1].Rows)
	require.Equal(t, 3.25, *ops[1].ElapsedMs)
	require.Equal(t, "Filter", ops[2].OpType)
	require.Nil(t, ops[2].Rows)
	require.Nil(t, ops[2].ElapsedMs)
}

func TestMeasuredOps_RootStatsSurviveWhenSeedMissing(t *testing.T) {
	t.Parallel()
	// Project-rooted plans have no SeedOperator; operators stay structure-only
	// while root aggregates remain present (no fabricated zeros on operators).
	plan := &traversal.PhysicalPlan{
		Root: &traversal.PhysicalOperator{
			Type: traversal.OpProject,
			Children: []*traversal.PhysicalOperator{
				{Type: traversal.OpKindScan},
			},
		},
	}
	report := newExplainAnalyzeReport(plan, 4, 0.5)
	require.Equal(t, 4, report.RowsReturned)
	require.Equal(t, 0.5, report.ElapsedMs)
	require.NotEmpty(t, report.Operators)
	for _, op := range report.Operators {
		require.Nil(t, op.Rows)
		require.Nil(t, op.ElapsedMs)
	}

	data, err := json.Marshal(report)
	require.NoError(t, err)
	var raw map[string]any
	require.NoError(t, json.Unmarshal(data, &raw))
	require.Contains(t, raw, "rows_returned")
	require.Contains(t, raw, "elapsed_ms")
	opsRaw := raw["operators"].([]any)
	for i, entry := range opsRaw {
		op := entry.(map[string]any)
		_, hasRows := op["rows"]
		_, hasElapsed := op["elapsed_ms"]
		require.False(t, hasRows, "operators[%d] must omit rows without SeedOperator", i)
		require.False(t, hasElapsed, "operators[%d] must omit elapsed_ms without SeedOperator", i)
	}
}
