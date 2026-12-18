package query

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/storage"
)

func TestQueryCmd_ExplainAnalyzeRuntimeStats(t *testing.T) {
	tmpDir := t.TempDir()
	t.Cleanup(func() { _ = storage.RunProjectTestTeardown(storage.TempProjectTeardown(tmpDir, nil)) })
	t.Setenv("ZQK_PROJECT_ROOT", "")
	t.Setenv("ZQK_TEST_ROOT", tmpDir)

	cmd := NewQueryCmd()
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetArgs([]string{"--explain-analyze", `MATCH (b:backlog_item) RETURN b.id;`})
	require.NoError(t, cmd.Execute())

	out := buf.String()
	require.Contains(t, out, `"rows_returned"`)
	require.Contains(t, out, `"elapsed_ms"`)
	require.Contains(t, out, `"plan"`)
	require.Contains(t, out, `"index_seek_used"`)

	start := bytes.Index(buf.Bytes(), []byte("{"))
	require.GreaterOrEqual(t, start, 0)
	var report ExplainAnalyzeReport
	require.NoError(t, json.Unmarshal(buf.Bytes()[start:], &report))
	require.NotNil(t, report.Plan)
	require.NotNil(t, report.Plan.Root)
	require.GreaterOrEqual(t, report.RowsReturned, 0)
	require.GreaterOrEqual(t, report.ElapsedMs, 0.0)
}

func TestQueryCmd_ExplainAnalyzeFlagInHelp(t *testing.T) {
	cmd := NewQueryCmd()
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetArgs([]string{"--help"})
	require.NoError(t, cmd.Execute())
	help := buf.String()
	require.Contains(t, help, "--explain-analyze")
	require.Contains(t, help, "rows_returned")
}
