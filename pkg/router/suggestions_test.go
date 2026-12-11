package router

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDetectSequenceSuggestions_DeterministicRules(t *testing.T) {
	t.Parallel()

	entries := []DecisionLogEntry{
		// Sequence 1: repeated reads followed by search -> zqk query
		{CommandWord: "cat", Action: ActionFallback, TargetTool: "system"},
		{CommandWord: "cat", Action: ActionFallback, TargetTool: "system"},
		{CommandWord: "head", Action: ActionFallback, TargetTool: "system"},
		{CommandWord: "grep", Action: ActionIntercept, TargetTool: "zqk grep"},

		// Sequence 2: export + edit + import -> zqk object update --field / zqk object bulk update
		{CommandWord: "yq", Action: ActionFallback, TargetTool: "system"},
		{CommandWord: "sed", Action: ActionFallback, TargetTool: "system"},
		{CommandWord: "mv", Action: ActionFallback, TargetTool: "system"},

		// Sequence 3: copy/tar before risky changes -> zqk system state-commit + zqk system state-diff
		{CommandWord: "tar", Action: ActionFallback, TargetTool: "system"},
		{CommandWord: "rm", Action: ActionFallback, TargetTool: "system"},
		{CommandWord: "cp", Action: ActionFallback, TargetTool: "system"},
		{CommandWord: "sed", Action: ActionFallback, TargetTool: "system"},
	}

	first := DetectSequenceSuggestions(entries)
	second := DetectSequenceSuggestions(entries)

	// Reproducibility: identical logs always produce identical suggestions.
	require.Equal(t, first, second)
	require.Len(t, first, 3)

	// Sorted by Occurrences desc, then RuleID asc.
	assert.Equal(t, SeqRuleSnapshotBeforeMutation, first[0].RuleID)
	assert.Equal(t, 2, first[0].Occurrences)
	assert.Contains(t, first[0].SuggestedCommand, "zqk system state-commit")
	assert.Contains(t, first[0].SuggestedCommand, "zqk system state-diff")

	byRule := make(map[string]SequenceSuggestion, len(first))
	for _, s := range first {
		byRule[s.RuleID] = s
	}

	readSearch, ok := byRule[SeqRuleProcessReadThenSearch]
	require.True(t, ok)
	assert.Equal(t, 1, readSearch.Occurrences)
	assert.Equal(t, "zqk query", readSearch.SuggestedCommand)

	expEditImp, ok := byRule[SeqRuleExportEditImport]
	require.True(t, ok)
	assert.Equal(t, 1, expEditImp.Occurrences)
	assert.Contains(t, expEditImp.SuggestedCommand, "zqk object update --field")
	assert.Contains(t, expEditImp.SuggestedCommand, "zqk object bulk update")
}

func TestSummarizeDecisions_FallenThroughAndSequences(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	logEntries := []DecisionLogEntry{
		{CommandWord: "jq", Action: ActionFallback, TargetTool: "system", Reason: ReasonPassthroughFallback},
		{CommandWord: "jq", Action: ActionFallback, TargetTool: "system", Reason: ReasonPassthroughFallback},
		{CommandWord: "jq", Action: ActionFallback, TargetTool: "system", Reason: ReasonPassthroughFallback},
		{CommandWord: "cat", Action: ActionFallback, TargetTool: "system", Reason: ReasonPassthroughFallback},
		{CommandWord: "cat", Action: ActionFallback, TargetTool: "system", Reason: ReasonPassthroughFallback},
		{CommandWord: "grep", Action: ActionIntercept, TargetTool: "zqk grep", Reason: ReasonSpecializedToolSelected},
		{CommandWord: "tar", Action: ActionFallback, TargetTool: "system", Reason: ReasonPassthroughFallback},
		{CommandWord: "sed", Action: ActionFallback, TargetTool: "system", Reason: ReasonPassthroughFallback},
	}
	for _, ev := range logEntries {
		require.NoError(t, RecordDecision(root, ev))
	}

	stats, err := SummarizeDecisions(root)
	require.NoError(t, err)

	// Verify fallen-through command ranking and catalogue matching vs "no zqk equivalent".
	require.NotEmpty(t, stats.FallenThroughCommands)
	assert.Equal(t, "jq", stats.FallenThroughCommands[0].CommandWord)
	assert.Equal(t, uint64(3), stats.FallenThroughCommands[0].Count)
	assert.Equal(t, NoZQKEquivalent, stats.FallenThroughCommands[0].SuggestedCommand)

	byWord := make(map[string]FallenThroughCommandStat)
	for _, f := range stats.FallenThroughCommands {
		byWord[f.CommandWord] = f
	}
	assert.Equal(t, "zqk object get", byWord["cat"].SuggestedCommand)
	assert.Equal(t, "zqk system state-commit", byWord["tar"].SuggestedCommand)
	assert.Equal(t, "zqk object update", byWord["sed"].SuggestedCommand)
	assert.Equal(t, NoZQKEquivalent, byWord["jq"].SuggestedCommand)

	// Verify sequence suggestions were populated deterministically.
	require.NotEmpty(t, stats.SequenceSuggestions)
	analyzed, err := AnalyzeDecisionLog(root)
	require.NoError(t, err)
	assert.Equal(t, stats.SequenceSuggestions, analyzed)
}
