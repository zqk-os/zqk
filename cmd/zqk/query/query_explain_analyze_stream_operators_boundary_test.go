package query_test

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/cmd/zqk/query"
	"github.com/zqk-os/zqk/pkg/storage"
)

// Boundary coverage for stream HeaderFrame operators[]
// (BLI-1797604274531483000-80232721).

func TestExplainStream_WithoutAnalyzeOmitsOperators(t *testing.T) {
	tmpDir := t.TempDir()
	t.Cleanup(func() { _ = storage.RunProjectTestTeardown(storage.TempProjectTeardown(tmpDir, nil)) })
	t.Setenv("ZQK_PROJECT_ROOT", "")
	t.Setenv("ZQK_TEST_ROOT", tmpDir)

	cmd := query.NewQueryCmd()
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetArgs([]string{
		"--explain",
		"--format", "stream",
		`MATCH (b:backlog_item) RETURN b.id;`,
	})
	require.NoError(t, cmd.Execute())

	var header map[string]any
	require.NoError(t, json.Unmarshal(bytes.Split(buf.Bytes(), []byte("\n"))[0], &header))
	require.Equal(t, "header", header["frame_type"])
	_, hasOps := header["operators"]
	require.False(t, hasOps, "non-analyze stream must not embed operators[]")
	require.Contains(t, header, "physical_plan")
}

func TestExplainAnalyzeStream_ParseFailureEmitsNoOperatorsHeader(t *testing.T) {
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
	require.NotContains(t, combined, `"operators"`)
	require.NotContains(t, combined, `"rows_returned"`)
}

func TestPlainStream_OmitsOperators(t *testing.T) {
	tmpDir := t.TempDir()
	t.Cleanup(func() { _ = storage.RunProjectTestTeardown(storage.TempProjectTeardown(tmpDir, nil)) })
	t.Setenv("ZQK_PROJECT_ROOT", "")
	t.Setenv("ZQK_TEST_ROOT", tmpDir)

	cmd := query.NewQueryCmd()
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetArgs([]string{"--format", "stream", `MATCH (b:backlog_item) RETURN b.id;`})
	require.NoError(t, cmd.Execute())

	var header map[string]any
	require.NoError(t, json.Unmarshal(bytes.Split(buf.Bytes(), []byte("\n"))[0], &header))
	_, hasOps := header["operators"]
	require.False(t, hasOps)
	_, hasPlan := header["physical_plan"]
	require.False(t, hasPlan)
}
