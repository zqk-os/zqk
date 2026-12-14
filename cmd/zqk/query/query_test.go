package query_test

import (
	"bytes"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/cmd/zqk/query"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestQueryCmd_Help(t *testing.T) {
	cmd := query.NewQueryCmd()
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetArgs([]string{"--help"})
	err := cmd.Execute()
	require.NoError(t, err)
	require.Contains(t, buf.String(), "ZPARQL")
}

func TestQueryCmd_ExecuteFile(t *testing.T) {
	tmpDir := t.TempDir()
	t.Cleanup(func() { _ = storage.RunProjectTestTeardown(storage.TempProjectTeardown(tmpDir, nil)) })
	t.Setenv("ZQK_PROJECT_ROOT", "")
	t.Setenv("ZQK_TEST_ROOT", tmpDir)
	queryFile := filepath.Join(tmpDir, "test.zparql")
	err := fileutil.WriteFile(queryFile, []byte("MATCH (b:backlog_item) RETURN b.id;"), 0644)
	require.NoError(t, err)

	cmd := query.NewQueryCmd()
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetArgs([]string{"--file", queryFile, "-f", "json"})
	err = cmd.Execute()
	require.NoError(t, err)
	require.Contains(t, buf.String(), `"headers"`)
}

func TestQueryCmd_ExecuteDirectString(t *testing.T) {
	tmpDir := t.TempDir()
	t.Cleanup(func() { _ = storage.RunProjectTestTeardown(storage.TempProjectTeardown(tmpDir, nil)) })
	t.Setenv("ZQK_PROJECT_ROOT", "")
	t.Setenv("ZQK_TEST_ROOT", tmpDir)

	cmd := query.NewQueryCmd()
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetArgs([]string{"MATCH (b:backlog_item) RETURN b.id;", "--format", "table"})
	err := cmd.Execute()
	require.NoError(t, err)
	require.Contains(t, buf.String(), "No matches found.")
}

func TestQueryCmd_ExecuteWildcard(t *testing.T) {
	tmpDir := t.TempDir()
	t.Cleanup(func() { _ = storage.RunProjectTestTeardown(storage.TempProjectTeardown(tmpDir, nil)) })
	t.Setenv("ZQK_PROJECT_ROOT", "")
	t.Setenv("ZQK_TEST_ROOT", tmpDir)

	cmd := query.NewQueryCmd()
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetArgs([]string{"MATCH (n) RETURN n.id;", "--format", "json"})
	err := cmd.Execute()
	require.NoError(t, err)
	require.Contains(t, buf.String(), `"headers"`)
}

func TestQueryCmd_InteractiveREPL_HelpAndExit(t *testing.T) {
	tmpDir := t.TempDir()
	t.Cleanup(func() { _ = storage.RunProjectTestTeardown(storage.TempProjectTeardown(tmpDir, nil)) })
	t.Setenv("ZQK_PROJECT_ROOT", "")
	t.Setenv("ZQK_TEST_ROOT", tmpDir)

	cmd := query.NewQueryCmd()
	var outBuf, errBuf bytes.Buffer
	cmd.SetOut(&outBuf)
	cmd.SetErr(&errBuf)
	cmd.SetIn(bytes.NewBufferString(".help\n.exit\n"))
	cmd.SetArgs([]string{"--interactive"})

	err := cmd.Execute()
	require.NoError(t, err)
	output := outBuf.String()
	require.Contains(t, output, "ZPARQL Interactive Graph Query Console")
	require.Contains(t, output, "Available Meta-Commands:")
	require.Contains(t, output, ".help")
	require.Contains(t, output, ".kinds")
	require.Contains(t, output, "Exiting ZPARQL console. Goodbye!")
}

func TestQueryCmd_InteractiveREPL_MetaCommands(t *testing.T) {
	tmpDir := t.TempDir()
	t.Cleanup(func() { _ = storage.RunProjectTestTeardown(storage.TempProjectTeardown(tmpDir, nil)) })
	t.Setenv("ZQK_PROJECT_ROOT", "")
	t.Setenv("ZQK_TEST_ROOT", tmpDir)

	input := ".kinds\n.tables\n.schema\n.schema goal\n.format json\n.visualize on\n.clear\n.quit\n"

	cmd := query.NewQueryCmd()
	var outBuf, errBuf bytes.Buffer
	cmd.SetOut(&outBuf)
	cmd.SetErr(&errBuf)
	cmd.SetIn(bytes.NewBufferString(input))
	cmd.SetArgs([]string{"-i"})

	err := cmd.Execute()
	require.NoError(t, err)
	output := outBuf.String()
	require.Contains(t, output, "Indexed Object Kinds:")
	require.Contains(t, output, "Indexed Graph Relationships & Edges:")
	require.Contains(t, output, "Available Schemas")
	require.Contains(t, output, "Output format set to: json")
	require.Contains(t, output, "Graph path visualizer mode enabled.")
	require.Contains(t, output, "Query buffer cleared.")
	require.Contains(t, output, "Exiting ZPARQL console. Goodbye!")
}

func TestQueryCmd_InteractiveREPL_MultiLineQuery(t *testing.T) {
	tmpDir := t.TempDir()
	t.Cleanup(func() { _ = storage.RunProjectTestTeardown(storage.TempProjectTeardown(tmpDir, nil)) })
	t.Setenv("ZQK_PROJECT_ROOT", "")
	t.Setenv("ZQK_TEST_ROOT", tmpDir)

	input := "MATCH (b:backlog_item)\nRETURN b.id;\n.exit\n"

	cmd := query.NewQueryCmd()
	var outBuf, errBuf bytes.Buffer
	cmd.SetOut(&outBuf)
	cmd.SetErr(&errBuf)
	cmd.SetIn(bytes.NewBufferString(input))
	cmd.SetArgs([]string{"repl"})

	err := cmd.Execute()
	require.NoError(t, err)
	output := outBuf.String()
	require.Contains(t, output, "ZPARQL Interactive Graph Query Console")
	require.Contains(t, output, "No matches found")
	require.Contains(t, output, "Exiting ZPARQL console. Goodbye!")
}

func TestQueryCmd_VisualizeFlag(t *testing.T) {
	tmpDir := t.TempDir()
	t.Cleanup(func() { _ = storage.RunProjectTestTeardown(storage.TempProjectTeardown(tmpDir, nil)) })
	t.Setenv("ZQK_PROJECT_ROOT", "")
	t.Setenv("ZQK_TEST_ROOT", tmpDir)

	cmd := query.NewQueryCmd()
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetArgs([]string{"MATCH (n) RETURN n.id;", "--visualize"})
	err := cmd.Execute()
	require.NoError(t, err)
	require.Contains(t, buf.String(), "ZPARQL Graph Path Visualization")
}

func TestQueryCmd_ShortFormatFlagJSON(t *testing.T) {
	tmpDir := t.TempDir()
	t.Cleanup(func() { _ = storage.RunProjectTestTeardown(storage.TempProjectTeardown(tmpDir, nil)) })
	t.Setenv("ZQK_PROJECT_ROOT", "")
	t.Setenv("ZQK_TEST_ROOT", tmpDir)

	cmd := query.NewQueryCmd()
	formatFlag := cmd.Flag("format")
	require.NotNil(t, formatFlag)
	require.Equal(t, "f", formatFlag.Shorthand)

	fileFlag := cmd.Flag("file")
	require.NotNil(t, fileFlag)
	require.Empty(t, fileFlag.Shorthand)

	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetArgs([]string{"MATCH (b:backlog_item) RETURN b.id;", "-f", "json"})
	err := cmd.Execute()
	require.NoError(t, err)
	require.Contains(t, buf.String(), `"headers"`)
}

func TestQueryCmd_UnknownKindFailsClosed(t *testing.T) {
	tmpDir := t.TempDir()
	t.Cleanup(func() { _ = storage.RunProjectTestTeardown(storage.TempProjectTeardown(tmpDir, nil)) })
	t.Setenv("ZQK_PROJECT_ROOT", "")
	t.Setenv("ZQK_TEST_ROOT", tmpDir)

	cases := []struct {
		name  string
		query string
	}{
		{
			name:  "single unknown kind",
			query: "MATCH (x:nosuchkind) RETURN x.id;",
		},
		{
			name:  "wildcard with unknown kind",
			query: "MATCH (a)-[:goal_refs]->(x:nosuchkind) RETURN x.id;",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cmd := query.NewQueryCmd()
			var buf bytes.Buffer
			cmd.SetOut(&buf)
			cmd.SetErr(&buf)
			cmd.SetArgs([]string{tc.query})
			err := cmd.Execute()
			require.Error(t, err)
			require.Contains(t, err.Error(), "unknown object kind: nosuchkind")
		})
	}
}

func TestQueryCmd_HelpMultiHopExample(t *testing.T) {
	cmd := query.NewQueryCmd()
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetArgs([]string{"--help"})
	err := cmd.Execute()
	require.NoError(t, err)
	helpText := buf.String()
	require.Contains(t, helpText, "MATCH (b:backlog_item)-[:requirement_refs]->(r:requirement)-[:criteria_refs]->(c:criteria) RETURN b.id AS bli, r.id AS req, c.title AS criterion;")
	require.Contains(t, helpText, "--file query.zparql -f json")
	require.NotContains(t, helpText, "-[:items]->")
}
