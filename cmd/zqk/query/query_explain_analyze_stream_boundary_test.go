package query_test

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/cmd/zqk/query"
	"github.com/zqk-os/zqk/pkg/storage"
)

// Boundary & fail-closed coverage for --explain-analyze + --format stream|envelope
// (CRIT-1797600887994581000-668edf82 / BLI-1797600887994581000-f9acc4b0).

func TestQueryExplainAnalyzeStream_ParseFailureEmitsNoAnalyzeHeader(t *testing.T) {
	tmpDir := t.TempDir()
	t.Cleanup(func() { _ = storage.RunProjectTestTeardown(storage.TempProjectTeardown(tmpDir, nil)) })
	t.Setenv("ZQK_PROJECT_ROOT", "")
	t.Setenv("ZQK_TEST_ROOT", tmpDir)

	cmd := query.NewQueryCmd()
	var out, errBuf bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errBuf)
	cmd.SetArgs([]string{"--explain-analyze", "--format", "stream", "NOT VALID ZPARQL ;;;"})
	require.Error(t, cmd.Execute())

	combined := out.String() + errBuf.String()
	require.NotContains(t, combined, `"frame_type"`)
	require.NotContains(t, combined, `"rows_returned"`)
	require.NotContains(t, combined, `"elapsed_ms"`)
	require.NotContains(t, combined, `"physical_plan"`)
}

func TestQueryExplainAnalyzeStream_IncompatibleWithExplain(t *testing.T) {
	cmd := query.NewQueryCmd()
	var out, errBuf bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errBuf)
	cmd.SetArgs([]string{
		"--explain",
		"--explain-analyze",
		"--format", "stream",
		`MATCH (b:backlog_item) RETURN b.id;`,
	})
	err := cmd.Execute()
	require.Error(t, err)
	msg := err.Error() + " " + errBuf.String()
	require.Contains(t, msg, "explain-analyze")
	require.NotContains(t, out.String()+errBuf.String(), `"rows_returned"`)
	require.NotContains(t, out.String()+errBuf.String(), `"frame_type"`)
}

func TestQueryExplainAnalyzeStream_IncompatibleWithVisualFormat(t *testing.T) {
	cmd := query.NewQueryCmd()
	var out, errBuf bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errBuf)
	cmd.SetArgs([]string{
		"--explain-analyze",
		"--format", "visual",
		`MATCH (b:backlog_item) RETURN b.id;`,
	})
	err := cmd.Execute()
	require.Error(t, err)
	msg := err.Error() + " " + errBuf.String()
	require.Contains(t, msg, "incompatible")
	require.Contains(t, msg, "--format visual")
	require.NotContains(t, out.String()+errBuf.String(), `"rows_returned"`)
	require.NotContains(t, out.String()+errBuf.String(), `"elapsed_ms"`)
}
