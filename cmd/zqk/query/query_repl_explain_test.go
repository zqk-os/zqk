package query_test

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/cmd/zqk/query"
	"github.com/zqk-os/zqk/pkg/storage"
)

func TestQueryREPL_ExplainAfterSuccessfulQuery(t *testing.T) {
	tmpDir := t.TempDir()
	t.Cleanup(func() { _ = storage.RunProjectTestTeardown(storage.TempProjectTeardown(tmpDir, nil)) })
	t.Setenv("ZQK_PROJECT_ROOT", "")
	t.Setenv("ZQK_TEST_ROOT", tmpDir)

	cmd := query.NewQueryCmd()
	var out, errBuf bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errBuf)
	cmd.SetIn(bytes.NewBufferString(
		"MATCH (b:backlog_item) RETURN b.id;\n.explain\n.exit\n",
	))
	cmd.SetArgs([]string{"--interactive"})

	require.NoError(t, cmd.Execute())
	combined := out.String() + errBuf.String()
	require.Contains(t, combined, `"index_seek_used"`)
	require.Contains(t, combined, `"pushdown_done"`)
	require.Contains(t, combined, `"root"`)
	require.Contains(t, combined, "KindScan")
	require.NotContains(t, combined, "No physical plan available")
}

func TestQueryREPL_HelpListsExplain(t *testing.T) {
	tmpDir := t.TempDir()
	t.Cleanup(func() { _ = storage.RunProjectTestTeardown(storage.TempProjectTeardown(tmpDir, nil)) })
	t.Setenv("ZQK_PROJECT_ROOT", "")
	t.Setenv("ZQK_TEST_ROOT", tmpDir)

	cmd := query.NewQueryCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetIn(bytes.NewBufferString(".help\n.exit\n"))
	cmd.SetArgs([]string{"--interactive"})
	require.NoError(t, cmd.Execute())
	require.Contains(t, out.String(), ".explain")
	require.Contains(t, out.String(), "PhysicalPlan")
}
