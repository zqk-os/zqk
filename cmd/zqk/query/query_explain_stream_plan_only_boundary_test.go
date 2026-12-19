package query

import (
	"bytes"
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// Fail-closed stream --explain plan-only boundaries
// (BLI-1797638241526260000-ad5f22b4 / CRIT-1797638241526260000-696d781d).

func TestWriteStreamExplainPlan_NilPlanFailsClosed(t *testing.T) {
	var buf bytes.Buffer
	err := writeStreamExplainPlan(context.Background(), &buf, streamExplainPlanOnlyQuery, nil, nil)
	require.Error(t, err)
	require.Contains(t, err.Error(), "query planning failed")
	require.Empty(t, buf.String())
}

func TestWriteStreamExplainPlan_NilASTStillEmitsPlanHeaderAndEOS(t *testing.T) {
	idx, ast := streamExplainPlanOnlyIndex(t, "BLI-SP-B1")
	plan, err := PlanIndexedQuery(idx, ast)
	require.NoError(t, err)

	var buf bytes.Buffer
	require.NoError(t, writeStreamExplainPlan(context.Background(), &buf, streamExplainPlanOnlyQuery, nil, plan))
	frames := decodeStreamExplainFrames(t, buf.String())
	require.Len(t, frames, 2)
	require.Equal(t, "header", frames[0]["frame_type"])
	require.Equal(t, "trailer", frames[1]["frame_type"])
	require.EqualValues(t, 0, frames[1]["total_records"])
	_, hasPlan := frames[0]["physical_plan"]
	require.True(t, hasPlan)
}

func TestQueryCmd_ExplainStreamPlanOnly_ParseFailureEmitsNoFrames(t *testing.T) {
	tmpDir := t.TempDir()
	t.Cleanup(func() { require.NoError(t, storage.RunProjectTestTeardown(storage.TempProjectTeardown(tmpDir, nil))) })
	t.Setenv("ZQK_PROJECT_ROOT", "")
	t.Setenv("ZQK_TEST_ROOT", tmpDir)

	cmd := NewQueryCmd()
	var out, errBuf bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errBuf)
	cmd.SetArgs([]string{"--explain", "--format", "stream", "NOT VALID ZPARQL ;;;"})
	require.Error(t, cmd.Execute())
	combined := out.String() + errBuf.String()
	require.NotContains(t, combined, `"frame_type"`)
	require.NotContains(t, combined, `"physical_plan"`)
}

func TestQueryCmd_ExplainStreamPlanOnly_ZeroMatchesOmitsChunks(t *testing.T) {
	tmpDir := t.TempDir()
	t.Cleanup(func() { require.NoError(t, storage.RunProjectTestTeardown(storage.TempProjectTeardown(tmpDir, nil))) })
	t.Setenv("ZQK_PROJECT_ROOT", "")
	t.Setenv("ZQK_TEST_ROOT", tmpDir)

	cmd := NewQueryCmd()
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetArgs([]string{
		"--explain", "--format", "stream",
		`MATCH (b:backlog_item) WHERE b.status == "nonexistent_xyz" RETURN b.id;`,
	})
	require.NoError(t, cmd.Execute())
	frames := decodeStreamExplainFrames(t, buf.String())
	require.Len(t, frames, 2)
	require.EqualValues(t, 0, frames[1]["total_records"])
	require.NotContains(t, buf.String(), `"frame_type":"chunk"`)
	require.Contains(t, buf.String(), `"physical_plan"`)
	require.Contains(t, buf.String(), "EOS_FINALIZED")
	require.NoError(t, VerifyPortableStream(&buf))
}

func TestQueryCmd_StreamWithoutExplainStillOmitsPhysicalPlan(t *testing.T) {
	tmpDir := t.TempDir()
	t.Cleanup(func() { require.NoError(t, storage.RunProjectTestTeardown(storage.TempProjectTeardown(tmpDir, nil))) })
	t.Setenv("ZQK_PROJECT_ROOT", "")
	t.Setenv("ZQK_TEST_ROOT", tmpDir)

	cmd := NewQueryCmd()
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetArgs([]string{"--format", "stream", streamExplainPlanOnlyQuery})
	require.NoError(t, cmd.Execute())
	frames := decodeStreamExplainFrames(t, buf.String())
	require.Equal(t, "header", frames[0]["frame_type"])
	_, hasPlan := frames[0]["physical_plan"]
	require.False(t, hasPlan, "stream without --explain must not embed physical_plan")
}

func TestQueryCmd_ExplainAnalyzeStreamStillExecutes(t *testing.T) {
	tmpDir := t.TempDir()
	t.Cleanup(func() { require.NoError(t, storage.RunProjectTestTeardown(storage.TempProjectTeardown(tmpDir, nil))) })
	t.Setenv("ZQK_PROJECT_ROOT", "")
	t.Setenv("ZQK_TEST_ROOT", tmpDir)

	cmd := NewQueryCmd()
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetArgs([]string{"--explain-analyze", "--format", "stream", streamExplainPlanOnlyQuery})
	require.NoError(t, cmd.Execute())
	frames := decodeStreamExplainFrames(t, buf.String())
	require.Equal(t, "header", frames[0]["frame_type"])
	_, hasRows := frames[0]["rows_returned"]
	require.True(t, hasRows, "explain-analyze stream still records rows_returned")
	_, hasElapsed := frames[0]["elapsed_ms"]
	require.True(t, hasElapsed, "explain-analyze stream still records elapsed_ms")
	_, hasPlan := frames[0]["physical_plan"]
	require.True(t, hasPlan)
}

func TestStreamExplainAnalyze_SeededIndexStillEmitsResultChunks(t *testing.T) {
	idx, ast := streamExplainPlanOnlyIndex(t, "BLI-SP-B2")
	result, plan, err := ExecuteIndexedQuery(context.Background(), idx, ast)
	require.NoError(t, err)
	require.Len(t, result.Rows, 1)
	require.True(t, plan.SeedMetricsSet)

	var buf bytes.Buffer
	report := newExplainAnalyzeReport(plan, len(result.Rows), 1.0)
	require.NoError(t, StreamQueryResultAnalyze(
		context.Background(),
		&buf,
		streamExplainPlanOnlyQuery,
		result,
		traversal.DefaultStreamChunkSize,
		traversal.DefaultStreamBufferCapacity,
		report,
	))
	require.Contains(t, buf.String(), `"frame_type":"chunk"`)
	require.Contains(t, buf.String(), `"rows_returned"`)
}
