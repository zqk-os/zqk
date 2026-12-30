package agent

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/spf13/cobra"
)

const (
	maxClaudeCodeSystemMessageRunes = 140
	minClaudeCodeWordBreakRunes     = 60
)

func ensureClaudeCodeRawOutputFlag(cmd *cobra.Command, rawOutput *bool) {
	if cmd == nil || rawOutput == nil {
		return
	}
	if cmd.Flags().Lookup("raw-output") == nil {
		cmd.Flags().BoolVar(rawOutput, "raw-output", false, "Emit raw hook-decision JSON without Claude Code systemMessage/suppressOutput defaults")
	}
}

func claudeCodeSystemMessage(reason, fallback string) string {
	s := normalizeClaudeCodeSummary(reason)
	if s == "" {
		s = normalizeClaudeCodeSummary(fallback)
	}
	return truncateClaudeCodeSummary(s, maxClaudeCodeSystemMessageRunes)
}

func claudeCodePreToolUseSystemMessage(subagentType string) string {
	t := strings.TrimSpace(subagentType)
	if t == "" {
		return "zqk: hydrated subagent prompt with kernel context"
	}
	return claudeCodeSystemMessage(
		fmt.Sprintf("zqk: hydrated %s subagent prompt with kernel context", t),
		"zqk: hydrated subagent prompt with kernel context",
	)
}

func normalizeClaudeCodeSummary(raw string) string {
	s := continuationPolicyIDPattern.ReplaceAllString(raw, "")
	s = strings.ReplaceAll(s, "()", "")
	s = strings.Join(strings.Fields(s), " ")
	s = strings.TrimLeft(s, ":;,- ")
	return strings.TrimSpace(s)
}

func truncateClaudeCodeSummary(s string, maxRunes int) string {
	if maxRunes <= 3 || utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	runes := []rune(s)
	cut := maxRunes - 3
	for i := cut; i >= minClaudeCodeWordBreakRunes; i-- {
		if unicode.IsSpace(runes[i]) {
			cut = i
			break
		}
	}
	trimmed := strings.TrimRight(string(runes[:cut]), " \t\n\r.,;:-")
	if trimmed == "" {
		trimmed = string(runes[:maxRunes-3])
	}
	return trimmed + "..."
}
