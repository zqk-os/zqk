package query_test

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/cmd/zqk/query"
	"github.com/zqk-os/zqk/pkg/storage"
)

func TestQueryREPL_ExplainWithoutPriorPlanFailsClosed(t *testing.T) {
	tmpDir := t.TempDir()
	t.Cleanup(func() { _ = storage.RunProjectTestTeardown(storage.TempProjectTeardown(tmpDir, nil)) })
	t.Setenv("ZQK_PROJECT_ROOT", "")
	t.Setenv("ZQK_TEST_ROOT", tmpDir)

	cmd := query.NewQueryCmd()
	var out, errBuf bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errBuf)
	cmd.SetIn(bytes.NewBufferString(".explain\n.exit\n"))
	cmd.SetArgs([]string{"--interactive"})

	require.NoError(t, cmd.Execute(), "REPL itself should remain open after fail-closed .explain")
	combined := out.String() + errBuf.String()
	require.Contains(t, combined, "No physical plan available")
	require.NotContains(t, combined, `"index_seek_used"`)
	require.NotContains(t, combined, `"pushdown_done"`)
}

func TestQueryREPL_ExplainClearedAfterParseFailure(t *testing.T) {
	tmpDir := t.TempDir()
	t.Cleanup(func() { _ = storage.RunProjectTestTeardown(storage.TempProjectTeardown(tmpDir, nil)) })
	t.Setenv("ZQK_PROJECT_ROOT", "")
	t.Setenv("ZQK_TEST_ROOT", tmpDir)

	cmd := query.NewQueryCmd()
	var out, errBuf bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errBuf)
	cmd.SetIn(bytes.NewBufferString(
		"MATCH (b:backlog_item) RETURN b.id;\n.explain\nNOT VALID ZPARQL ;;;\n.explain\n.exit\n",
	))
	cmd.SetArgs([]string{"--interactive"})

	require.NoError(t, cmd.Execute())
	combined := out.String() + errBuf.String()
	require.Contains(t, combined, "No physical plan available",
		"parse failure must clear last plan so subsequent .explain fails closed")
}
