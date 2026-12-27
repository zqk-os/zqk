package system

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/strutil"
	"github.com/zqk-os/zqk/pkg/telemetry/llmtranscript"
)

func pinnedMetricsRows() []*clipkg.CommandMetrics {
	return []*clipkg.CommandMetrics{
		{
			NormalizedCmd:   "system check ünï",
			InvocationCount: 10, SuccessCount: 8, AdvisoryCount: 1, FailureCount: 1, TimeoutCount: 0,
			AvgDuration: 500 * time.Millisecond, BaselineDuration: 5 * time.Second, ErrorRate: 10,
			ExitCodes: map[string]int{"2": 1, "1": 3}, ErrorClasses: map[string]int{"timeout": 2},
		},
		{
			NormalizedCmd:   "object list --kind backlog_item --status planned — ünïcödé overflow",
			InvocationCount: 1234567, SuccessCount: 1234567, TimeoutCount: 12345678,
			AvgDuration: 150 * time.Second, BaselineDuration: 0, ErrorRate: 100,
		},
	}
}

func TestStrutilFormattingMetricsTable(t *testing.T) {
	got := string(formatMetricsTable(pinnedMetricsRows()))
	want := strings.Join([]string{
		"Commands: 2 | Invocations: 1234577 | Failures: 1 (0.0%) | Advisory: 1 | Timeouts: 12345678\n",
		"\n",
		"Command Metrics Summary\n",
		"=======================\n",
		"\n",
		"Command                                         Count Success Advisory  Failed  Avg Time  Baseline   Err % Timeout  Non-Zero Exits\n",
		"----------------------------------------------------------------------------------------------------------------------------------------\n",
		"system check ünï                                   10       8        1       1     500ms      5.0s   10.0%       0  exit=1:3,2:1 [timeout:2]\n",
		"object list --kind backlog_item --status p... 1234567 1234567        0       0      2.5m       0ms  100.0% 12345678  -\n",
		"\n",
		"Total commands: 2\n",
	}, "")
	assert.Equal(t, want, got)
}

func pinnedLLMReport() *llmtranscript.EvaluationReport {
	return &llmtranscript.EvaluationReport{
		ConversationsAnalyzed: 2, TotalSteps: 40, TotalTurns: 12,
		ModelRankings: []llmtranscript.ModelMetrics{
			{
				Model: "claude-opus", Rank: 1, CompositeScore: 92.25, ToolAccuracy: 0.955, SelfCorrectionRate: 0.5,
				SuccessfulToolCalls: 21, TotalToolCalls: 22, TokensPerSuccess: 1234.5,
				TopFailurePatterns: []llmtranscript.FailurePattern{{Tool: "Read", Pattern: "missing file", Count: 1, Sample: "line one\nline two"}},
				PromptHoningTips:   []string{"Prefer Grep"},
			},
			{Model: "gpt-ünï", Rank: 10, CompositeScore: 5, TotalToolCalls: 3},
		},
	}
}

func TestStrutilFormattingLLMRankingTable(t *testing.T) {
	got := formatTableReport(pinnedLLMReport())
	want := strings.Join([]string{
		"\n",
		"=== LLM Interaction Telemetry & Model Correctness Report ===\n",
		"Conversations Analyzed: 2 | Total Steps: 40 | Total Evaluated Turns: 12\n",
		"\n",
		"RANK   MODEL         SCORE      TOOL ACCURACY   RECOVERY RATE   TOOL CALLS   TOKENS/SUCCESS\n",
		"----   -----         -----      -------------   -------------   ----------   --------------\n",
		"#1     claude-opus   92.2/100   95.5%           50.0%           21/22        1234\n",
		"#10    gpt-ünï       5.0/100    0.0%            0.0%            0/3          0\n",
		"\n",
		"--- Empirical Failure Archetypes: claude-opus ---\n",
		"  • [Read] missing file (count: 1)\n",
		"    Sample: line one line two\n",
		"\n",
		"--- Actionable Prompt Honing Guidance: claude-opus ---\n",
		"  → Prefer Grep\n",
		"\n",
	}, "")
	assert.Equal(t, want, got)
}

func TestStrutilFormattingLLMEmptyRankings(t *testing.T) {
	got := formatTableReport(&llmtranscript.EvaluationReport{ConversationsAnalyzed: 1, TotalSteps: 3})
	want := "\n=== LLM Interaction Telemetry & Model Correctness Report ===\n" +
		"Conversations Analyzed: 1 | Total Steps: 3 | Total Evaluated Turns: 0\n\n" +
		"No model interaction turns detected.\n"
	assert.Equal(t, want, got)
}

func TestStrutilFormattingLLMRenderYAML(t *testing.T) {
	var buf bytes.Buffer
	cmd := NewLLMMetricsCmd()
	cmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &buf))
	require.NoError(t, renderReport(cmd, pinnedLLMReport(), "yaml"))
	assert.Contains(t, buf.String(), "conversations_analyzed: 2\n")
	assert.Contains(t, buf.String(), "model: claude-opus\n")
}

func TestStrutilFormattingLLMMissingFlags(t *testing.T) {
	flags := []string{"file", "dir", "model", "format"}
	for i, missing := range flags {
		cmd := &cobra.Command{Use: "llm"}
		for _, name := range flags[:i] {
			cmd.Flags().String(name, "", "")
		}
		err := runLLMMetrics(cmd, nil)
		require.Error(t, err, missing)
		assert.Contains(t, err.Error(), missing)
	}
}

func TestStrutilFormattingReminderDurations(t *testing.T) {
	age := map[time.Duration]string{
		0: "0s", 29*time.Second + 500*time.Millisecond: "30s", 59*time.Second + 600*time.Millisecond: "60s",
		time.Minute: "1m", 59*time.Minute + 45*time.Second: "60m", time.Hour: "1.0h", 26*time.Hour + 3*time.Minute: "26.1h",
	}
	for d, want := range age {
		assert.Equal(t, want, strutil.FormatDurationAge(d), d.String())
	}
	decimal := map[time.Duration]string{
		999 * time.Millisecond: "999ms", time.Second: "1.0s", 59*time.Second + 960*time.Millisecond: "60.0s",
		time.Minute: "1.0m", 3 * time.Hour: "180.0m",
	}
	for d, want := range decimal {
		assert.Equal(t, want, strutil.FormatDurationDecimal(d), d.String())
	}
}

func TestStrutilFormattingNoActiveReminders(t *testing.T) {
	var out bytes.Buffer
	cmd := NewRemindersCmd()
	cmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &out))
	require.NoError(t, showReminders(cli.ContextForProjectRoot(t.TempDir()), cmd))
	assert.Equal(t, "✅ No active reminders\n", out.String())
}

func TestStrutilFormattingHolonJSON(t *testing.T) {
	var buf bytes.Buffer
	handled, err := writeStructuredHolonOutput(&buf, map[string]any{"b": "<x&y>", "a": []int{1, 2}}, holonFormatJSON)
	require.NoError(t, err)
	assert.True(t, handled)
	assert.Equal(t, "{\n  \"a\": [\n    1,\n    2\n  ],\n  \"b\": \"\\u003cx\\u0026y\\u003e\"\n}\n", buf.String())
}
