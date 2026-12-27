package workflow

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	pkgsystem "github.com/zqk-os/zqk/pkg/system"
	"github.com/zqk-os/zqk/pkg/workflow/whatsnext"
)

func TestStrutilFormattingLLMSpendLinePlurals(t *testing.T) {
	cases := []struct {
		summary whatsnext.LLMSpendSummary
		want    string
	}{
		{
			summary: whatsnext.LLMSpendSummary{Runs: 1, ErrorRuns: 1, TotalCostUSD: 0.1234, TotalTokens: 500, TopModel: " gpt-5 "},
			want:    "\nLLM Spend (24h): $0.1234 across 1 run (1 error), 500 tokens, top model: gpt-5 (see: zqk agent usage --since 24h)\n",
		},
		{
			summary: whatsnext.LLMSpendSummary{Window: "7d", Runs: 3, ErrorRuns: 2, TotalCostUSD: 1.5, TotalTokens: 12000},
			want:    "\nLLM Spend (7d): $1.5000 across 3 runs (2 errors), 12000 tokens (see: zqk agent usage --since 7d)\n",
		},
		{
			summary: whatsnext.LLMSpendSummary{Window: "1h"},
			want:    "\nLLM Spend (1h): $0.0000 across 0 runs, 0 tokens (see: zqk agent usage --since 1h)\n",
		},
	}
	for _, tc := range cases {
		assert.Equal(t, tc.want, formatWhatsNextLLMSpendLine(&tc.summary))
	}
}

func TestStrutilFormattingRemedyGuidanceGlyph(t *testing.T) {
	out := whatsNextOut{RemedyReport: &pkgsystem.RemedyReport{
		TotalApplied: 1,
		Outcomes: []pkgsystem.RemedyOutcome{
			{Plan: pkgsystem.RemedyPlan{Title: "Rebuild index"}, Applied: true, Detail: "index rebuilt"},
			{Plan: pkgsystem.RemedyPlan{Title: "Skipped"}, Applied: false},
		},
	}}
	var b strings.Builder
	writeWhatsNextTableGuidance(&b, out)
	assert.Equal(t, "\nPrecondition & Hygiene Auto-Remedy:\n  ✓ Rebuild index: index rebuilt\n", b.String())
}

func TestStrutilFormattingAddedToPlanMessage(t *testing.T) {
	got := addedToPlanMessage("BLI-1", "PRI-1", "MIL-1", "high")
	assert.Equal(t, "✓ Backlog item BLI-1 added to plan PRI-1 (milestone: MIL-1, priority: high, status: planned)", got)
}
