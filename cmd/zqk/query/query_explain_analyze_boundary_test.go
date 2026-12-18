package query_test

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/cmd/zqk/query"
	"github.com/zqk-os/zqk/pkg/storage"
)

func TestQueryExplainAnalyze_ParseFailureNoPartialStats(t *testing.T) {
	tmpDir := t.TempDir()
	t.Cleanup(func() { _ = storage.RunProjectTestTeardown(storage.TempProjectTeardown(tmpDir, nil)) })
	t.Setenv("ZQK_PROJECT_ROOT", "")
	t.Setenv("ZQK_TEST_ROOT", tmpDir)

	cmd := query.NewQueryCmd()
	var out, errBuf bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errBuf)
	cmd.SetArgs([]string{"--explain-analyze", "NOT VALID ZPARQL ;;;"})
	require.Error(t, cmd.Execute())
	combined := out.String() + errBuf.String()
	require.NotContains(t, combined, `"rows_returned"`)
	require.NotContains(t, combined, `"elapsed_ms"`)
	require.NotContains(t, combined, `"index_seek_used"`)
}

func TestQueryExplainAnalyze_ZeroMatchesStillReturnsStats(t *testing.T) {
	tmpDir := t.TempDir()
	t.Cleanup(func() { _ = storage.RunProjectTestTeardown(storage.TempProjectTeardown(tmpDir, nil)) })
	t.Setenv("ZQK_PROJECT_ROOT", "")
	t.Setenv("ZQK_TEST_ROOT", tmpDir)

	cmd := query.NewQueryCmd()
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetArgs([]string{
		"--explain-analyze",
		`MATCH (b:backlog_item) WHERE b.status == "nonexistent_xyz" RETURN b.id;`,
	})
	require.NoError(t, cmd.Execute())
	body := buf.String()
	require.Contains(t, body, `"rows_returned"`)
	require.Contains(t, body, `"elapsed_ms"`)
	require.Contains(t, body, `"plan"`)

	start := bytes.IndexByte([]byte(body), '{')
	require.GreaterOrEqual(t, start, 0)
	var report map[string]any
	require.NoError(t, json.Unmarshal([]byte(body[start:]), &report))
	require.EqualValues(t, 0, report["rows_returned"])
}

func TestQueryExplainAnalyze_IncompatibleWithExplain(t *testing.T) {
	cmd := query.NewQueryCmd()
	var out, errBuf bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errBuf)
	cmd.SetArgs([]string{"--explain", "--explain-analyze", `MATCH (b:backlog_item) RETURN b.id;`})
	err := cmd.Execute()
	require.Error(t, err)
	require.Contains(t, err.Error()+" "+errBuf.String(), "explain-analyze")
}
