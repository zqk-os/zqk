package query_test

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/cmd/zqk/query"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/traversal"
)

func TestQueryCmd_ExplainAnalyzeWithStreamEmbedsReportInHeader(t *testing.T) {
	tmpDir := t.TempDir()
	t.Cleanup(func() { _ = storage.RunProjectTestTeardown(storage.TempProjectTeardown(tmpDir, nil)) })
	t.Setenv("ZQK_PROJECT_ROOT", "")
	t.Setenv("ZQK_TEST_ROOT", tmpDir)

	cmd := query.NewQueryCmd()
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetArgs([]string{
		"--explain-analyze",
		"--format", "stream",
		`MATCH (b:backlog_item) RETURN b.id;`,
	})
	require.NoError(t, cmd.Execute())

	lines := bytes.Split(bytes.TrimSpace(buf.Bytes()), []byte("\n"))
	require.GreaterOrEqual(t, len(lines), 2, "expect header + trailer at minimum")

	var header map[string]any
	require.NoError(t, json.Unmarshal(lines[0], &header))
	require.Equal(t, "header", header["frame_type"])

	planRaw, ok := header["physical_plan"]
	require.True(t, ok, "header must include physical_plan")
	planBytes, err := json.Marshal(planRaw)
	require.NoError(t, err)
	var plan traversal.PhysicalPlan
	require.NoError(t, json.Unmarshal(planBytes, &plan))
	require.NotNil(t, plan.Root)
	require.Equal(t, traversal.OpProject, plan.Root.Type)
	require.Equal(t, traversal.OpKindScan, traversal.PlanScanRoot(&plan).Type)

	_, hasRows := header["rows_returned"]
	require.True(t, hasRows, "header must include rows_returned")
	_, hasElapsed := header["elapsed_ms"]
	require.True(t, hasElapsed, "header must include elapsed_ms")
	require.GreaterOrEqual(t, header["rows_returned"].(float64), 0.0)
	require.GreaterOrEqual(t, header["elapsed_ms"].(float64), 0.0)

	require.Contains(t, string(buf.Bytes()), `"end_token"`)
	require.NoError(t, query.VerifyPortableStream(&buf))
}

func TestQueryCmd_ExplainAnalyzeStreamRoundTripPortable(t *testing.T) {
	tmpDir := t.TempDir()
	t.Cleanup(func() { _ = storage.RunProjectTestTeardown(storage.TempProjectTeardown(tmpDir, nil)) })
	t.Setenv("ZQK_PROJECT_ROOT", "")
	t.Setenv("ZQK_TEST_ROOT", tmpDir)

	cmd := query.NewQueryCmd()
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetArgs([]string{"--explain-analyze", "-f", "stream", `MATCH (b:backlog_item) RETURN b.id;`})
	require.NoError(t, cmd.Execute())
	require.NoError(t, query.VerifyPortableStream(&buf))
}

func TestQueryCmd_ExplainAnalyzeWithEnvelopeEmbedsReportInHeader(t *testing.T) {
	tmpDir := t.TempDir()
	t.Cleanup(func() { _ = storage.RunProjectTestTeardown(storage.TempProjectTeardown(tmpDir, nil)) })
	t.Setenv("ZQK_PROJECT_ROOT", "")
	t.Setenv("ZQK_TEST_ROOT", tmpDir)

	cmd := query.NewQueryCmd()
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetArgs([]string{
		"--explain-analyze",
		"--format", "envelope",
		`MATCH (b:backlog_item) RETURN b.id;`,
	})
	require.NoError(t, cmd.Execute())

	var header map[string]any
	require.NoError(t, json.Unmarshal(bytes.Split(buf.Bytes(), []byte("\n"))[0], &header))
	require.Equal(t, "header", header["frame_type"])
	require.Contains(t, header, "physical_plan")
	require.Contains(t, header, "rows_returned")
	require.Contains(t, header, "elapsed_ms")
}
