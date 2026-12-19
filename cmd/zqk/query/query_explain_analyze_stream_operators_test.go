package query_test

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/cmd/zqk/query"
	"github.com/zqk-os/zqk/pkg/storage"
)

func TestQueryCmd_ExplainAnalyzeStreamHeaderEmbedsOperators(t *testing.T) {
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
	require.GreaterOrEqual(t, len(lines), 2)

	var header map[string]any
	require.NoError(t, json.Unmarshal(lines[0], &header))
	require.Equal(t, "header", header["frame_type"])
	require.Contains(t, header, "physical_plan")
	require.Contains(t, header, "rows_returned")
	require.Contains(t, header, "elapsed_ms")

	opsRaw, ok := header["operators"].([]any)
	require.True(t, ok, "header must embed operators[]")
	require.NotEmpty(t, opsRaw)
	first, ok := opsRaw[0].(map[string]any)
	require.True(t, ok)
	require.NotEmpty(t, first["op_type"])
	require.NotEmpty(t, first["id"])
	_, hasRows := first["rows"]
	_, hasElapsed := first["elapsed_ms"]
	require.True(t, hasRows, "seed operator in stream header must carry measured rows")
	require.True(t, hasElapsed, "seed operator in stream header must carry measured elapsed_ms")

	require.NoError(t, query.VerifyPortableStream(bytes.NewReader(buf.Bytes())))
}

func TestQueryCmd_ExplainAnalyzeEnvelopeHeaderEmbedsOperators(t *testing.T) {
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
	require.Contains(t, header, "operators")
}
