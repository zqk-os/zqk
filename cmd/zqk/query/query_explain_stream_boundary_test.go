package query_test

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/cmd/zqk/query"
	"github.com/zqk-os/zqk/pkg/storage"
)

func TestQueryExplainStream_WithoutExplainOmitsPhysicalPlan(t *testing.T) {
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
	require.Equal(t, "header", header["frame_type"])
	_, hasPlan := header["physical_plan"]
	require.False(t, hasPlan, "stream without --explain must not embed physical_plan")
}

func TestQueryExplainStream_ParseFailureEmitsNoFrames(t *testing.T) {
	tmpDir := t.TempDir()
	t.Cleanup(func() { _ = storage.RunProjectTestTeardown(storage.TempProjectTeardown(tmpDir, nil)) })
	t.Setenv("ZQK_PROJECT_ROOT", "")
	t.Setenv("ZQK_TEST_ROOT", tmpDir)

	cmd := query.NewQueryCmd()
	var out, errBuf bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errBuf)
	cmd.SetArgs([]string{"--explain", "--format", "stream", "NOT VALID ZPARQL ;;;"})
	require.Error(t, cmd.Execute())
	combined := out.String() + errBuf.String()
	require.NotContains(t, combined, `"frame_type"`)
	require.NotContains(t, combined, `"physical_plan"`)
}

func TestQueryExplainStream_ZeroMatchesStillEmitsHeaderPlanAndEOS(t *testing.T) {
	tmpDir := t.TempDir()
	t.Cleanup(func() { _ = storage.RunProjectTestTeardown(storage.TempProjectTeardown(tmpDir, nil)) })
	t.Setenv("ZQK_PROJECT_ROOT", "")
	t.Setenv("ZQK_TEST_ROOT", tmpDir)

	cmd := query.NewQueryCmd()
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetArgs([]string{
		"--explain", "--format", "stream",
		`MATCH (b:backlog_item) WHERE b.status == "nonexistent_xyz" RETURN b.id;`,
	})
	require.NoError(t, cmd.Execute())
	body := buf.String()
	require.Contains(t, body, `"physical_plan"`)
	require.Contains(t, body, `"end_token"`)
	require.Contains(t, body, "EOS_FINALIZED")
	require.NoError(t, query.VerifyPortableStream(bytes.NewBufferString(body)))
}
