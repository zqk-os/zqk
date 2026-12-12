package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	mcpcore "github.com/zqk-os/zqk/pkg/mcp"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func executeListToolsForTest(t *testing.T, args ...string) string {
	t.Helper()
	t.Setenv(zqkenv.MCPProfile().Name(), mcpcore.ToolProfileFull)

	var buf bytes.Buffer
	root := &cobra.Command{Use: "zqk"}
	root.PersistentFlags().StringP("format", "f", "", "Output format")
	root.AddCommand(NewMCPCmd())
	root.SetOut(&buf)
	root.SetErr(&buf)
	root.SetArgs(append([]string{"mcp", "list-tools"}, args...))

	ctx := pkgctx.WithCommandOutputWriter(context.Background(), &buf)
	require.NoError(t, root.ExecuteContext(ctx))
	return buf.String()
}

func TestListToolsCmd_DefaultPlainText(t *testing.T) {
	raw := executeListToolsForTest(t)
	trimmed := strings.TrimSpace(raw)
	require.NotEmpty(t, trimmed)

	lines := strings.Split(trimmed, "\n")
	require.NotEmpty(t, lines)
	assert.False(t, strings.HasPrefix(trimmed, "{"), "default output must remain plain newline-separated tool names")
	for _, line := range lines {
		assert.NotEmpty(t, strings.TrimSpace(line))
		assert.NotContains(t, line, "  # ", "plain output without --with-command should not include command path comments")
	}
}

func TestListToolsCmd_FormatJSON(t *testing.T) {
	cases := []struct {
		name string
		args []string
	}{
		{name: "long flag json", args: []string{"--format", "json"}},
		{name: "short flag json", args: []string{"-f", "json"}},
		{name: "case insensitive JSON", args: []string{"--format", "JSON"}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw := executeListToolsForTest(t, tc.args...)
			require.True(t, strings.HasSuffix(raw, "\n"), "JSON output must end with a trailing newline")

			var payload listToolsPayload
			require.NoError(t, json.Unmarshal([]byte(raw), &payload), "output must be valid JSON: %s", raw)
			assert.Equal(t, mcpcore.ToolProfileFull, payload.Profile)
			assert.Equal(t, len(payload.Tools), payload.Count)
			require.NotEmpty(t, payload.Tools)
			assert.NotContains(t, raw, `"command_path"`)
			for _, tool := range payload.Tools {
				assert.NotEmpty(t, tool.Name)
			}
		})
	}
}

func TestListToolsCmd_FormatYAML(t *testing.T) {
	cases := []struct {
		name string
		args []string
	}{
		{name: "long flag yaml", args: []string{"--format", "yaml"}},
		{name: "short flag yaml", args: []string{"-f", "yaml"}},
		{name: "case insensitive YAML", args: []string{"--format", "YAML"}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw := executeListToolsForTest(t, tc.args...)
			require.NotEmpty(t, strings.TrimSpace(raw))

			var payload listToolsPayload
			require.NoError(t, yaml.Unmarshal([]byte(raw), &payload), "output must be valid YAML: %s", raw)
			assert.Equal(t, mcpcore.ToolProfileFull, payload.Profile)
			assert.Equal(t, len(payload.Tools), payload.Count)
			require.NotEmpty(t, payload.Tools)
			for _, tool := range payload.Tools {
				assert.NotEmpty(t, tool.Name)
			}
		})
	}
}

func TestListToolsCmd_FormatTablePreservesPlainOutput(t *testing.T) {
	raw := executeListToolsForTest(t, "--format", "table")
	trimmed := strings.TrimSpace(raw)
	require.NotEmpty(t, trimmed)
	assert.False(t, strings.HasPrefix(trimmed, "{"))
	assert.False(t, strings.HasPrefix(trimmed, "profile:"))
}

func TestWriteStructuredListTools_WithCommand(t *testing.T) {
	tools := []mcpcore.Tool{
		{
			Name:        "zqk_object_list",
			Description: "List kernel objects",
			InputSchema: map[string]any{
				"properties": map[string]any{
					"_command_path": map[string]any{
						"default": "object list",
					},
				},
			},
		},
		{
			Name:        "zqk_system_check",
			Description: "Check system health",
		},
		{
			Name:        "custom_unmapped_tool",
			Description: "Synthetic unmapped tool",
		},
	}

	t.Run("json with command_path", func(t *testing.T) {
		var buf bytes.Buffer
		require.NoError(t, writeStructuredListTools(&buf, listToolsFormatJSON, mcpcore.ToolProfileKernel, tools, true))
		raw := buf.String()
		require.True(t, strings.HasSuffix(raw, "\n"))

		var payload listToolsPayload
		require.NoError(t, json.Unmarshal([]byte(raw), &payload))
		assert.Equal(t, mcpcore.ToolProfileKernel, payload.Profile)
		assert.Equal(t, 3, payload.Count)
		require.Len(t, payload.Tools, 3)
		assert.Equal(t, "object list", payload.Tools[0].CommandPath)
		assert.Equal(t, "system check", payload.Tools[1].CommandPath)
		assert.Empty(t, payload.Tools[2].CommandPath)
	})

	t.Run("json omits command_path when withCommand is false", func(t *testing.T) {
		var buf bytes.Buffer
		require.NoError(t, writeStructuredListTools(&buf, listToolsFormatJSON, mcpcore.ToolProfileKernel, tools, false))
		assert.NotContains(t, buf.String(), `"command_path"`)
	})

	t.Run("yaml with command_path", func(t *testing.T) {
		var buf bytes.Buffer
		require.NoError(t, writeStructuredListTools(&buf, listToolsFormatYAML, mcpcore.ToolProfileKernel, tools, true))

		var payload listToolsPayload
		require.NoError(t, yaml.Unmarshal(buf.Bytes(), &payload))
		assert.Equal(t, mcpcore.ToolProfileKernel, payload.Profile)
		assert.Equal(t, 3, payload.Count)
		require.Len(t, payload.Tools, 3)
		assert.Equal(t, "object list", payload.Tools[0].CommandPath)
		assert.Equal(t, "system check", payload.Tools[1].CommandPath)
		assert.Empty(t, payload.Tools[2].CommandPath)
	})
}

func TestListToolsCmd_WithCommandAndDeterministicOrder(t *testing.T) {
	out1 := executeListToolsForTest(t, "--with-command")
	out2 := executeListToolsForTest(t, "--with-command")
	assert.Equal(t, out1, out2, "mcp list-tools output must be deterministically sorted between runs")

	lines := strings.Split(strings.TrimSpace(out1), "\n")
	require.NotEmpty(t, lines)
	hasCommandComment := false
	for i := 1; i < len(lines); i++ {
		namePrev := strings.Fields(lines[i-1])[0]
		nameCurr := strings.Fields(lines[i])[0]
		assert.LessOrEqual(t, namePrev, nameCurr, "tools must be sorted alphabetically")
	}
	for _, line := range lines {
		if strings.Contains(line, "  # ") {
			hasCommandComment = true
			break
		}
	}
	assert.True(t, hasCommandComment, "--with-command must include '# <command>' annotations")
}
