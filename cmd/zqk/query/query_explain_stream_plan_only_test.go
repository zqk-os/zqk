package query

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// Stream --explain must project PhysicalPlan without executing
// (BLI-1797638241526259500-8dd6ba40 / PRI-1797638259663337000-f357452b).

const streamExplainPlanOnlyQuery = `MATCH (b:backlog_item) RETURN b.id;`

func streamExplainPlanOnlyIndex(t *testing.T, nodeID string) (*traversal.GraphIndex, *traversal.QueryAST) {
	t.Helper()
	idx := traversal.NewGraphIndex()
	idx.AddNode(nodeID, "backlog_item", map[string]any{"id": nodeID, "status": "active"})
	ast, err := traversal.ParseZPARQL(streamExplainPlanOnlyQuery)
	require.NoError(t, err)
	return idx, ast
}

func decodeStreamExplainFrames(t *testing.T, raw string) []map[string]any {
	t.Helper()
	raw = strings.TrimSpace(raw)
	require.NotEmpty(t, raw)
	lines := strings.Split(raw, "\n")
	frames := make([]map[string]any, 0, len(lines))
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var frame map[string]any
		require.NoError(t, json.Unmarshal([]byte(line), &frame), "line=%q", line)
		require.Contains(t, frame, "frame_type")
		frames = append(frames, frame)
	}
	return frames
}

func TestStreamExplainPlanOnly_OmitsChunksWhenIndexWouldMatch(t *testing.T) {
	idx, ast := streamExplainPlanOnlyIndex(t, "BLI-SP-1")
	executed, _, err := ExecuteIndexedQuery(context.Background(), idx, ast)
	require.NoError(t, err)
	require.Len(t, executed.Rows, 1, "seeded index must produce a row if the query executes")

	plan, err := PlanIndexedQuery(idx, ast)
	require.NoError(t, err)
	require.False(t, plan.SeedMetricsSet)
	require.False(t, plan.ProjectMetricsSet)

	var buf bytes.Buffer
	require.NoError(t, writeStreamExplainPlan(context.Background(), &buf, streamExplainPlanOnlyQuery, ast, plan))

	frames := decodeStreamExplainFrames(t, buf.String())
	require.Len(t, frames, 2, "plan-only stream explain emits header + trailer only")
	require.Equal(t, "header", frames[0]["frame_type"])
	require.Equal(t, "trailer", frames[1]["frame_type"])
	require.EqualValues(t, 0, frames[1]["total_records"])
	require.NotContains(t, buf.String(), `"frame_type":"chunk"`)

	planRaw, ok := frames[0]["physical_plan"]
	require.True(t, ok, "header must include physical_plan")
	planBytes, err := json.Marshal(planRaw)
	require.NoError(t, err)
	var streamed traversal.PhysicalPlan
	require.NoError(t, json.Unmarshal(planBytes, &streamed))
	require.NotNil(t, streamed.Root)
	require.Equal(t, traversal.OpProject, streamed.Root.Type)
	_, hasRows := frames[0]["rows_returned"]
	require.False(t, hasRows, "plan-only stream explain omits analyze rows_returned")
	_, hasElapsed := frames[0]["elapsed_ms"]
	require.False(t, hasElapsed, "plan-only stream explain omits analyze elapsed_ms")
}

func TestQueryCmd_ExplainStreamPlanOnlyOmitsResultChunks(t *testing.T) {
	tmpDir := t.TempDir()
	t.Cleanup(func() { require.NoError(t, storage.RunProjectTestTeardown(storage.TempProjectTeardown(tmpDir, nil))) })
	t.Setenv("ZQK_PROJECT_ROOT", "")
	t.Setenv("ZQK_TEST_ROOT", tmpDir)

	cmd := NewQueryCmd()
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetArgs([]string{"--explain", "--format", "stream", streamExplainPlanOnlyQuery})
	require.NoError(t, cmd.Execute())

	frames := decodeStreamExplainFrames(t, buf.String())
	require.GreaterOrEqual(t, len(frames), 2)
	require.Equal(t, "header", frames[0]["frame_type"])
	require.Equal(t, "trailer", frames[len(frames)-1]["frame_type"])
	require.EqualValues(t, 0, frames[len(frames)-1]["total_records"])
	require.NotContains(t, buf.String(), `"frame_type":"chunk"`)
	_, hasPlan := frames[0]["physical_plan"]
	require.True(t, hasPlan)
	require.NoError(t, VerifyPortableStream(&buf))
}

func TestQueryCmd_ExplainEnvelopePlanOnlyOmitsResultChunks(t *testing.T) {
	tmpDir := t.TempDir()
	t.Cleanup(func() { require.NoError(t, storage.RunProjectTestTeardown(storage.TempProjectTeardown(tmpDir, nil))) })
	t.Setenv("ZQK_PROJECT_ROOT", "")
	t.Setenv("ZQK_TEST_ROOT", tmpDir)

	cmd := NewQueryCmd()
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetArgs([]string{"--explain", "--format", "envelope", streamExplainPlanOnlyQuery})
	require.NoError(t, cmd.Execute())

	require.NotContains(t, buf.String(), `"frame_type":"chunk"`)
	require.Contains(t, buf.String(), `"physical_plan"`)
	require.NoError(t, VerifyPortableStream(&buf))
}
