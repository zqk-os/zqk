package search

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/strutil"
)

const (
	benchDefaultMaxTokens       = 2000
	benchBaselineMaxMatches     = 10000
	benchInputCostPerMillionUSD = 3.0
	benchTurnsBasis             = 100
)

// BenchReport captures a side-by-side self-benchmark comparing raw text search
// against token-budgeted indexed zgrep on the user's own repository (GH-1237).
// Baseline* fields use the same MatchCap as zgrep for an apples-to-apples comparison,
// while UncappedBaseline* fields separately report uncapped raw output when MatchCap truncated it.
type BenchReport struct {
	Query                           string  `json:"query" yaml:"query"`
	Repository                      string  `json:"repository" yaml:"repository"`
	ZgrepFormat                     string  `json:"zgrep_format,omitempty" yaml:"zgrep_format,omitempty"`
	MatchCap                        int     `json:"match_cap" yaml:"match_cap"`
	MaxTokens                       int     `json:"max_tokens" yaml:"max_tokens"`
	BaselineLatencyMs               float64 `json:"baseline_latency_ms" yaml:"baseline_latency_ms"`
	BaselineBytes                   int     `json:"baseline_bytes" yaml:"baseline_bytes"`
	BaselineEstimatedTokens         int     `json:"baseline_estimated_tokens" yaml:"baseline_estimated_tokens"`
	BaselineMatches                 int     `json:"baseline_matches" yaml:"baseline_matches"`
	UncappedBaselineMatches         int     `json:"uncapped_baseline_matches,omitempty" yaml:"uncapped_baseline_matches,omitempty"`
	UncappedBaselineBytes           int     `json:"uncapped_baseline_bytes,omitempty" yaml:"uncapped_baseline_bytes,omitempty"`
	UncappedBaselineEstimatedTokens int     `json:"uncapped_baseline_estimated_tokens,omitempty" yaml:"uncapped_baseline_estimated_tokens,omitempty"`
	UncappedTokenReductionPct       float64 `json:"uncapped_token_reduction_pct,omitempty" yaml:"uncapped_token_reduction_pct,omitempty"`
	ZgrepLatencyMs                  float64 `json:"zgrep_latency_ms" yaml:"zgrep_latency_ms"`
	ZgrepBytes                      int     `json:"zgrep_bytes" yaml:"zgrep_bytes"`
	ZgrepEstimatedTokens            int     `json:"zgrep_estimated_tokens" yaml:"zgrep_estimated_tokens"`
	ZgrepMatches                    int     `json:"zgrep_matches" yaml:"zgrep_matches"`
	TokenReductionPct               float64 `json:"token_reduction_pct" yaml:"token_reduction_pct"`
	EstimatedCostSavedPer100TurnsUS float64 `json:"estimated_cost_saved_per_100_turns_usd" yaml:"estimated_cost_saved_per_100_turns_usd"`
}

func formatRawLinesBytes(matches []Match) int {
	var buf bytes.Buffer
	for _, m := range matches {
		fmt.Fprintf(&buf, "%s:%d:%s\n", m.File, m.Line, m.LineContent)
	}
	return buf.Len()
}

// RunSelfBench executes an in-process side-by-side comparison of raw text search
// vs. token-budgeted indexed zgrep on e.projectRoot.
func (e *Engine) RunSelfBench(ctx context.Context, opts SearchOptions) (BenchReport, error) {
	zgrepFormat := "compact"
	if strings.EqualFold(strings.TrimSpace(opts.OutputFormat), "json") {
		zgrepFormat = "json"
	}

	effectiveMaxMatches := opts.MaxMatches
	if effectiveMaxMatches <= 0 {
		effectiveMaxMatches = DefaultMaxMatches
	}
	effectiveMaxTokens := opts.MaxTokens
	if effectiveMaxTokens <= 0 {
		effectiveMaxTokens = benchDefaultMaxTokens
	}

	report := BenchReport{
		Query:       opts.Query,
		Repository:  e.projectRoot,
		ZgrepFormat: zgrepFormat,
		MatchCap:    effectiveMaxMatches,
		MaxTokens:   effectiveMaxTokens,
	}

	// Arm 1: Raw text baseline (simulating grep -rn / rg).
	// Collect up to benchBaselineMaxMatches so we can report both apples-to-apples
	// capped baseline (same MatchCap as zgrep) and uncapped raw baseline explicitly.
	baselineOpts := opts
	baselineOpts.UseIndex = false
	baselineOpts.MaxTokens = 0
	baselineOpts.MaxMatches = benchBaselineMaxMatches
	baselineOpts.OutputFormat = "lines"
	baseStart := time.Now()
	baseRes, err := e.Search(ctx, baselineOpts)
	if err != nil {
		return report, fmt.Errorf("baseline search failed: %w", err)
	}
	report.BaselineLatencyMs = float64(time.Since(baseStart).Microseconds()) / 1000.0

	report.UncappedBaselineMatches = len(baseRes.Matches)
	report.UncappedBaselineBytes = formatRawLinesBytes(baseRes.Matches)
	report.UncappedBaselineEstimatedTokens = EstimateTokensFromBytes(report.UncappedBaselineBytes)

	cappedMatches := baseRes.Matches
	if len(cappedMatches) > effectiveMaxMatches {
		cappedMatches = baseRes.Matches[:effectiveMaxMatches]
	}
	report.BaselineMatches = len(cappedMatches)
	report.BaselineBytes = formatRawLinesBytes(cappedMatches)
	report.BaselineEstimatedTokens = EstimateTokensFromBytes(report.BaselineBytes)

	// Arm 2: Token-budgeted indexed zgrep payload (compact by default, or json if requested).
	zgrepOpts := opts
	zgrepOpts.UseIndex = true
	zgrepOpts.OutputFormat = zgrepFormat
	zgrepOpts.MaxMatches = effectiveMaxMatches
	zgrepOpts.MaxTokens = effectiveMaxTokens
	// Warm the index if not already warm so warm query latency reflects steady-state agent turns.
	if _, idxErr := e.LoadOrBuildIndex(zgrepOpts); idxErr != nil {
		return report, fmt.Errorf("failed warming trigram index for benchmark: %w", idxErr)
	}
	zgrepStart := time.Now()
	zgrepRes, err := e.Search(ctx, zgrepOpts)
	if err != nil {
		return report, fmt.Errorf("zgrep search failed: %w", err)
	}
	report.ZgrepLatencyMs = float64(time.Since(zgrepStart).Microseconds()) / 1000.0
	report.ZgrepMatches = len(zgrepRes.Matches)
	if zgrepFormat == "json" {
		zgrepPayload, marshalErr := json.MarshalIndent(zgrepRes, "", "  ")
		if marshalErr != nil {
			return report, fmt.Errorf("failed encoding zgrep benchmark payload: %w", marshalErr)
		}
		report.ZgrepBytes = len(zgrepPayload)
	} else {
		report.ZgrepBytes = len(FormatCompact(zgrepRes))
	}
	report.ZgrepEstimatedTokens = EstimateTokensFromBytes(report.ZgrepBytes)

	if report.BaselineEstimatedTokens > 0 {
		saved := report.BaselineEstimatedTokens - report.ZgrepEstimatedTokens
		report.TokenReductionPct = float64(saved) * 100.0 / float64(report.BaselineEstimatedTokens)
		if saved > 0 {
			report.EstimatedCostSavedPer100TurnsUS = (float64(saved) * benchTurnsBasis / 1_000_000.0) * benchInputCostPerMillionUSD
		}
	}
	if report.UncappedBaselineEstimatedTokens > 0 {
		uncappedSaved := report.UncappedBaselineEstimatedTokens - report.ZgrepEstimatedTokens
		report.UncappedTokenReductionPct = float64(uncappedSaved) * 100.0 / float64(report.UncappedBaselineEstimatedTokens)
	}
	return report, nil
}

const (
	benchRuleWidth       = 70
	benchSummaryKeyWidth = 26
)

var benchTableHeaders = []string{"Metric", "Raw Baseline", "zgrep (Budgeted)"}

// FormatBenchTable renders a crisp side-by-side human-readable self-benchmark table.
func FormatBenchTable(report BenchReport, nextStepHint string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "zgrep Self-Benchmark (%s)\n", report.Repository)
	fmt.Fprintf(&b, "Query: %q\n", report.Query)
	if report.ZgrepFormat != "" {
		fmt.Fprintf(&b, "Format: %s | Match Cap (-m): %d | Token Budget (--max-tokens): %d\n",
			report.ZgrepFormat, report.MatchCap, report.MaxTokens)
	}
	rule := strings.Repeat("-", benchRuleWidth) + "\n"
	b.WriteString(rule)
	b.WriteString(strutil.Table{
		Headers:         benchTableHeaders,
		HeaderRule:      "-",
		HeaderRuleWidth: benchRuleWidth,
		Rows: [][]string{
			{"Wall-Clock Latency", fmt.Sprintf("%.2f ms", report.BaselineLatencyMs), fmt.Sprintf("%.2f ms", report.ZgrepLatencyMs)},
			{"Matches Returned", strconv.Itoa(report.BaselineMatches), strconv.Itoa(report.ZgrepMatches)},
			{"Payload Bytes", strconv.Itoa(report.BaselineBytes), strconv.Itoa(report.ZgrepBytes)},
			{"Est. Tokens (approx chars/4)", strconv.Itoa(report.BaselineEstimatedTokens), strconv.Itoa(report.ZgrepEstimatedTokens)},
		},
		Separator: strutil.NarrowColumnSeparator,
		Widths:    []int{30, 18, 18},
		Align:     []strutil.Align{strutil.AlignLeft, strutil.AlignRight, strutil.AlignRight},
	}.String())
	b.WriteString(rule)
	pairs := []strutil.KeyValue{{Key: "Token Reduction", Value: fmt.Sprintf("%.1f%% (same -m %d cap)", report.TokenReductionPct, report.MatchCap)}}
	if report.UncappedBaselineMatches > report.BaselineMatches {
		pairs = append(pairs, strutil.KeyValue{Key: "Uncapped Raw Baseline", Value: fmt.Sprintf("%d matches, %d bytes, %d tokens (%.1f%% reduction vs uncapped)",
			report.UncappedBaselineMatches, report.UncappedBaselineBytes, report.UncappedBaselineEstimatedTokens, report.UncappedTokenReductionPct)})
	}
	pairs = append(pairs, strutil.KeyValue{Key: "Est. Saved / 100 Turns", Value: fmt.Sprintf("$%.2f (at $%.0f/1M input tokens)", report.EstimatedCostSavedPer100TurnsUS, benchInputCostPerMillionUSD)})
	b.WriteString(strutil.KeyValueBlock{
		Pairs:     pairs,
		KeySuffix: ":",
		Separator: strutil.NarrowColumnSeparator,
		KeyWidth:  benchSummaryKeyWidth,
	}.String())
	if strings.TrimSpace(nextStepHint) != "" {
		fmt.Fprintf(&b, "\nNext step: %s\n", nextStepHint)
	}
	return b.String()
}

// FormatBenchMarkdown renders a GitHub-Flavored Markdown self-benchmark table
// suitable for PR comments, RFCs, Slack summaries, and CI job summaries.
func FormatBenchMarkdown(report BenchReport, nextStepHint string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "## zgrep Self-Benchmark (`%s`)\n\n", report.Repository)
	fmt.Fprintf(&b, "- **Query:** `%s`\n", report.Query)
	if report.ZgrepFormat != "" {
		fmt.Fprintf(&b, "- **Format:** `%s` (Match Cap `-m %d`, Token Budget `--max-tokens %d`)\n",
			report.ZgrepFormat, report.MatchCap, report.MaxTokens)
	}
	fmt.Fprintf(&b, "- **Token Reduction:** **%.1f%%** (same `-m %d` cap)\n", report.TokenReductionPct, report.MatchCap)
	if report.UncappedBaselineMatches > report.BaselineMatches {
		fmt.Fprintf(&b, "- **Uncapped Raw Baseline:** %d matches, %d bytes, %d est. tokens (%.1f%% reduction vs uncapped)\n",
			report.UncappedBaselineMatches, report.UncappedBaselineBytes, report.UncappedBaselineEstimatedTokens, report.UncappedTokenReductionPct)
	}
	fmt.Fprintf(&b, "- **Est. Saved / 100 Turns:** **$%.2f** (at $%.0f/1M input tokens)\n\n", report.EstimatedCostSavedPer100TurnsUS, benchInputCostPerMillionUSD)
	b.WriteString("| Metric | Raw Baseline | zgrep (Budgeted) |\n")
	b.WriteString("|---|---:|---:|\n")
	fmt.Fprintf(&b, "| Wall-Clock Latency | %.2f ms | %.2f ms |\n", report.BaselineLatencyMs, report.ZgrepLatencyMs)
	fmt.Fprintf(&b, "| Matches Returned | %d | %d |\n", report.BaselineMatches, report.ZgrepMatches)
	fmt.Fprintf(&b, "| Payload Bytes | %d | %d |\n", report.BaselineBytes, report.ZgrepBytes)
	fmt.Fprintf(&b, "| Est. Tokens (approx chars/4) | %d | %d |\n", report.BaselineEstimatedTokens, report.ZgrepEstimatedTokens)
	if strings.TrimSpace(nextStepHint) != "" {
		fmt.Fprintf(&b, "\n> Next step: `%s`\n", nextStepHint)
	}
	return b.String()
}
