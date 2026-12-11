package router

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/paths"
	routerpkg "github.com/zqk-os/zqk/pkg/router"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestRouterCmd_Stats_FallenThroughAndSequences(t *testing.T) {
	tmpProject := t.TempDir()
	require.NoError(t, fileutil.EnsureDir(filepath.Join(tmpProject, paths.ProjectDataDir)))

	// Seed deterministic router_decisions.jsonl in temp project.
	entries := []routerpkg.DecisionLogEntry{
		{CommandWord: "jq", Action: routerpkg.ActionFallback, TargetTool: "system", Reason: routerpkg.ReasonPassthroughFallback},
		{CommandWord: "jq", Action: routerpkg.ActionFallback, TargetTool: "system", Reason: routerpkg.ReasonPassthroughFallback},
		{CommandWord: "cat", Action: routerpkg.ActionFallback, TargetTool: "system", Reason: routerpkg.ReasonPassthroughFallback},
		{CommandWord: "cat", Action: routerpkg.ActionFallback, TargetTool: "system", Reason: routerpkg.ReasonPassthroughFallback},
		{CommandWord: "grep", Action: routerpkg.ActionIntercept, TargetTool: "zqk grep", Reason: routerpkg.ReasonSpecializedToolSelected},
		{CommandWord: "tar", Action: routerpkg.ActionFallback, TargetTool: "system", Reason: routerpkg.ReasonPassthroughFallback},
		{CommandWord: "sed", Action: routerpkg.ActionFallback, TargetTool: "system", Reason: routerpkg.ReasonPassthroughFallback},
	}
	for _, ev := range entries {
		require.NoError(t, routerpkg.RecordDecision(tmpProject, ev))
	}

	origWd, err := os.Getwd()
	require.NoError(t, err)
	require.NoError(t, os.Chdir(tmpProject))
	t.Cleanup(func() { _ = os.Chdir(origWd) })
	t.Setenv("ZQK_PROJECT_ROOT", tmpProject)

	// 1. JSON format
	cmdJSON := NewRouterCmd()
	var jsonBuf bytes.Buffer
	cmdJSON.SetOut(&jsonBuf)
	cmdJSON.SetErr(&jsonBuf)
	cmdJSON.SetArgs([]string{"stats", "-f", "json"})
	require.NoError(t, cmdJSON.ExecuteContext(context.Background()))

	var stats routerpkg.RouterStats
	require.NoError(t, json.Unmarshal(jsonBuf.Bytes(), &stats))
	require.NotEmpty(t, stats.FallenThroughCommands)
	require.NotEmpty(t, stats.SequenceSuggestions)

	foundNoEquiv := false
	foundMatched := false
	for _, ft := range stats.FallenThroughCommands {
		if ft.CommandWord == "jq" && ft.SuggestedCommand == routerpkg.NoZQKEquivalent {
			foundNoEquiv = true
		}
		if ft.CommandWord == "tar" && ft.SuggestedCommand == "zqk system state-commit" {
			foundMatched = true
		}
	}
	assert.True(t, foundNoEquiv, "expected jq -> no zqk equivalent in stats json")
	assert.True(t, foundMatched, "expected tar -> zqk system state-commit in stats json")

	// 2. Table format
	cmdTable := NewRouterCmd()
	var tableBuf bytes.Buffer
	cmdTable.SetOut(&tableBuf)
	cmdTable.SetErr(&tableBuf)
	cmdTable.SetArgs([]string{"stats", "-f", "table"})
	require.NoError(t, cmdTable.ExecuteContext(context.Background()))

	tableOut := tableBuf.String()
	assert.Contains(t, tableOut, "Fallen-Through Commands:")
	assert.Contains(t, tableOut, "no zqk equivalent")
	assert.Contains(t, tableOut, "zqk system state-commit")
	assert.Contains(t, tableOut, "Detected Command Sequences:")
	assert.Contains(t, tableOut, "zqk query")

	// 3. YAML format
	cmdYAML := NewRouterCmd()
	var yamlBuf bytes.Buffer
	cmdYAML.SetOut(&yamlBuf)
	cmdYAML.SetErr(&yamlBuf)
	cmdYAML.SetArgs([]string{"stats", "-f", "yaml"})
	require.NoError(t, cmdYAML.ExecuteContext(context.Background()))
	assert.Contains(t, yamlBuf.String(), "fallen_through_commands:")
	assert.Contains(t, yamlBuf.String(), "sequence_suggestions:")
	assert.Contains(t, yamlBuf.String(), "no zqk equivalent")
}

func TestRouterCmd_Eval_Explain_CommandAndPlainLanguage(t *testing.T) {
	t.Parallel()

	t.Run("plain language task in JSON", func(t *testing.T) {
		cmd := NewRouterCmd()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetErr(&buf)
		cmd.SetArgs([]string{"eval", "--explain", "-f", "json", "snapshot process state before risky change"})
		require.NoError(t, cmd.ExecuteContext(context.Background()))

		var res routerpkg.ExplainResult
		require.NoError(t, json.Unmarshal(buf.Bytes(), &res))
		assert.True(t, res.HasEquivalent)
		assert.Equal(t, "task", res.InputKind)
		assert.Equal(t, "zqk system state-commit", res.SuggestedCommand)
		assert.NotEmpty(t, res.RewriteTemplate)
		assert.NotEmpty(t, res.Rationale)
		require.NotEmpty(t, res.MatchedRules)
		assert.Equal(t, routerpkg.RuleIDProcessStateSnapshot, res.MatchedRules[0].ID)
	})

	t.Run("plain language task in text", func(t *testing.T) {
		cmd := NewRouterCmd()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetErr(&buf)
		cmd.SetArgs([]string{"eval", "--explain", "-f", "text", "verify document checksum"})
		require.NoError(t, cmd.ExecuteContext(context.Background()))

		out := buf.String()
		assert.Contains(t, out, "Equivalent: true")
		assert.Contains(t, out, "zqk docman verify")
		assert.Contains(t, out, "Matched Rules:")
	})

	t.Run("shell command in YAML with forbidden note", func(t *testing.T) {
		cmd := NewRouterCmd()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetErr(&buf)
		cmd.SetArgs([]string{"eval", "--explain", "-f", "yaml", "--", "sed -i '' 's/a/b/' .zqk/process/requirements/REQ-001.yaml"})
		require.NoError(t, cmd.ExecuteContext(context.Background()))

		out := buf.String()
		assert.Contains(t, out, "has_equivalent: true")
		assert.Contains(t, out, "forbidden_raw: true")
		assert.Contains(t, out, "zqk object update")
	})

	t.Run("plain language agent token usage", func(t *testing.T) {
		cmd := NewRouterCmd()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetErr(&buf)
		cmd.SetArgs([]string{"eval", "--explain", "-f", "json", "check agent token usage"})
		require.NoError(t, cmd.ExecuteContext(context.Background()))

		var res routerpkg.ExplainResult
		require.NoError(t, json.Unmarshal(buf.Bytes(), &res))
		assert.True(t, res.HasEquivalent)
		assert.Equal(t, "zqk agent usage", res.SuggestedCommand)
	})
}
