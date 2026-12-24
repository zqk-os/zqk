package system

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/search/interceptor"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	// DefaultHealthDigestWindow is the default lookback window for rolling telemetry.
	DefaultHealthDigestWindow = 24 * time.Hour

	// DefaultAlignmentStaleTTL is the maximum age before a cached alignment snapshot is considered stale.
	DefaultAlignmentStaleTTL = 30 * time.Minute

	// DefaultAlignmentHealthyMinScore is the minimum alignment score (0-100) considered healthy.
	DefaultAlignmentHealthyMinScore = 90.0

	// DefaultAlignmentAttentionMinScore is the alignment score below which status escalates to attention.
	DefaultAlignmentAttentionMinScore = 70.0

	// DefaultSearchComplianceMinPct is the minimum zgrep compliance percentage considered healthy.
	DefaultSearchComplianceMinPct = 80.0

	// DefaultSearchComplianceAttentionPct is the compliance percentage below which status escalates to attention.
	DefaultSearchComplianceAttentionPct = 50.0

	// DefaultLLMErrorRateWarnPct is the LLM error rate percentage above which status degrades.
	DefaultLLMErrorRateWarnPct = 10.0

	// DefaultLLMErrorRateAttentionPct is the LLM error rate percentage above which status escalates to attention.
	DefaultLLMErrorRateAttentionPct = 25.0

	// HealthStatusHealthy indicates all workspace health signals meet healthy thresholds.
	HealthStatusHealthy = "healthy"
	// HealthStatusDegraded indicates one or more health signals are stale, missing, or below target.
	HealthStatusDegraded = "degraded"
	// HealthStatusAttention indicates severe or multiple concurrent health degradations requiring action.
	HealthStatusAttention = "attention"

	// AlignLatestRelPath is the project-data-relative path to the cached alignment snapshot.
	AlignLatestRelPath = "state/ambient/align-latest.json"

	digestLedgerInitialScanBufBytes = 64 * 1024
	digestLedgerMaxScanLineBytes    = 1024 * 1024
	digestCostRoundFactor           = 1e8
	digestPctRoundFactor            = 100
)

// HealthDigestOptions configures workspace health digest aggregation.
type HealthDigestOptions struct {
	ProjectRoot string
	Since       time.Duration
	Now         func() time.Time
}

// AlignmentDigest summarizes the cached strategic alignment snapshot.
type AlignmentDigest struct {
	Available         bool          `json:"available" yaml:"available"`
	Stale             bool          `json:"stale,omitempty" yaml:"stale,omitempty"`
	Score             float64       `json:"score" yaml:"score"`
	GoalsCount        int           `json:"goals_count,omitempty" yaml:"goals_count,omitempty"`
	ItemsWithGoals    int           `json:"items_with_goals,omitempty" yaml:"items_with_goals,omitempty"`
	ItemsWithoutGoals int           `json:"items_without_goals,omitempty" yaml:"items_without_goals,omitempty"`
	ItemsParked       int           `json:"items_parked,omitempty" yaml:"items_parked,omitempty"`
	ActiveVision      string        `json:"active_vision,omitempty" yaml:"active_vision,omitempty"`
	GapsCount         int           `json:"gaps_count,omitempty" yaml:"gaps_count,omitempty"`
	MeasuredAt        string        `json:"measured_at,omitempty" yaml:"measured_at,omitempty"`
	Age               time.Duration `json:"age,omitempty" yaml:"age,omitempty"`
	SourcePath        string        `json:"source_path,omitempty" yaml:"source_path,omitempty"`
}

// SearchROIDigest summarizes rolling zgrep compliance and token savings telemetry.
type SearchROIDigest struct {
	Available            bool                              `json:"available" yaml:"available"`
	TotalInvocations     int                               `json:"total_invocations" yaml:"total_invocations"`
	CompliantCount       int                               `json:"compliant_count" yaml:"compliant_count"`
	NonCompliantCount    int                               `json:"non_compliant_count" yaml:"non_compliant_count"`
	ComplianceRatePct    float64                           `json:"compliance_rate_pct" yaml:"compliance_rate_pct"`
	EstimatedTokensSaved int                               `json:"estimated_tokens_saved" yaml:"estimated_tokens_saved"`
	InterceptedByTool    map[string]int                    `json:"intercepted_by_tool,omitempty" yaml:"intercepted_by_tool,omitempty"`
	TopIntercepted       []interceptor.InterceptedToolStat `json:"top_intercepted,omitempty" yaml:"top_intercepted,omitempty"`
	SourcePath           string                            `json:"source_path,omitempty" yaml:"source_path,omitempty"`
}

// LLMSpendProviderStat aggregates rolling LLM usage for a single provider/model pair.
type LLMSpendProviderStat struct {
	Provider     string  `json:"provider" yaml:"provider"`
	Model        string  `json:"model" yaml:"model"`
	TotalRuns    int     `json:"total_runs" yaml:"total_runs"`
	SuccessRuns  int     `json:"success_runs" yaml:"success_runs"`
	ErrorRuns    int     `json:"error_runs" yaml:"error_runs"`
	TotalTokens  int     `json:"total_tokens" yaml:"total_tokens"`
	TotalCostUSD float64 `json:"total_cost_usd" yaml:"total_cost_usd"`
}

// LLMSpendDigest summarizes rolling LLM token consumption, spend, and error rate.
type LLMSpendDigest struct {
	Available        bool                   `json:"available" yaml:"available"`
	TotalRuns        int                    `json:"total_runs" yaml:"total_runs"`
	SuccessRuns      int                    `json:"success_runs" yaml:"success_runs"`
	ErrorRuns        int                    `json:"error_runs" yaml:"error_runs"`
	ErrorRatePct     float64                `json:"error_rate_pct" yaml:"error_rate_pct"`
	PromptTokens     int                    `json:"prompt_tokens" yaml:"prompt_tokens"`
	CompletionTokens int                    `json:"completion_tokens" yaml:"completion_tokens"`
	TotalTokens      int                    `json:"total_tokens" yaml:"total_tokens"`
	TotalCostUSD     float64                `json:"total_cost_usd" yaml:"total_cost_usd"`
	MalformedLines   int                    `json:"malformed_lines,omitempty" yaml:"malformed_lines,omitempty"`
	ByProviderModel  []LLMSpendProviderStat `json:"by_provider_model,omitempty" yaml:"by_provider_model,omitempty"`
	SourcePath       string                 `json:"source_path,omitempty" yaml:"source_path,omitempty"`
}

// HealthDigest is the read-only executive summary combining kernel alignment,
// search ROI compliance, and rolling LLM spend.
type HealthDigest struct {
	GeneratedAt   time.Time       `json:"generated_at" yaml:"generated_at"`
	Window        time.Duration   `json:"window" yaml:"window"`
	WindowLabel   string          `json:"window_label" yaml:"window_label"`
	OverallStatus string          `json:"overall_status" yaml:"overall_status"`
	Alignment     AlignmentDigest `json:"alignment" yaml:"alignment"`
	SearchROI     SearchROIDigest `json:"search_roi" yaml:"search_roi"`
	LLMSpend      LLMSpendDigest  `json:"llm_spend" yaml:"llm_spend"`
	Warnings      []string        `json:"warnings,omitempty" yaml:"warnings,omitempty"`
}

// BuildHealthDigest aggregates workspace health telemetry in read-only mode.
// Missing or empty telemetry files degrade gracefully into non-fatal warnings.
func BuildHealthDigest(opts HealthDigestOptions) (*HealthDigest, error) {
	root := strings.TrimSpace(opts.ProjectRoot)
	if root == "" {
		return nil, fmt.Errorf("project root is required to build workspace health digest")
	}

	now := resolveDigestNow(opts.Now)
	window := opts.Since
	if window <= 0 {
		window = DefaultHealthDigestWindow
	}
	cutoff := now.Add(-window)

	digest := &HealthDigest{
		GeneratedAt: now,
		Window:      window,
		WindowLabel: formatDigestWindowLabel(window),
	}

	var warnings []string
	align, alignWarns := collectAlignmentDigest(root, now)
	digest.Alignment = align
	warnings = append(warnings, alignWarns...)

	roi, roiWarns := collectSearchROIDigest(root, cutoff)
	digest.SearchROI = roi
	warnings = append(warnings, roiWarns...)

	spend, spendWarns := collectLLMSpendDigest(root, cutoff)
	digest.LLMSpend = spend
	warnings = append(warnings, spendWarns...)

	digest.OverallStatus, warnings = evaluateDigestHealth(digest, warnings)
	digest.Warnings = warnings
	return digest, nil
}

func collectAlignmentDigest(projectRoot string, now time.Time) (AlignmentDigest, []string) {
	relPath := filepath.Join(paths.ProjectDataDir, AlignLatestRelPath)
	alignPath := filepath.Join(projectRoot, relPath)
	out := AlignmentDigest{
		SourcePath: alignPath,
	}

	st, err := fileutil.Stat(alignPath)
	if err != nil || st.IsDir() {
		return out, []string{
			fmt.Sprintf("alignment snapshot unavailable (%s); refresh with `%s`",
				relPath,
				paths.CLIUsage("system", "align", "--format", "json", "-o", relPath),
			),
		}
	}

	rawBytes, err := fileutil.ReadFile(alignPath)
	if err != nil {
		return out, []string{fmt.Sprintf("alignment snapshot unreadable (%s): %v", relPath, err)}
	}
	if len(bytes.TrimSpace(rawBytes)) == 0 {
		return out, []string{fmt.Sprintf("alignment snapshot is empty (%s)", relPath)}
	}

	var payload map[string]any
	if err := json.Unmarshal(rawBytes, &payload); err != nil {
		return out, []string{fmt.Sprintf("alignment snapshot contains invalid JSON (%s)", relPath)}
	}

	out.Available = true
	out.Score = roundPct(extractAlignmentScore(payload))
	out.GoalsCount = digestFirstInt(payload, "goals_count")
	out.ActiveVision = digestFirstString(payload, "active_vision")

	if gw, ok := payload["goal_work"].(map[string]any); ok {
		out.ItemsWithGoals = digestFirstInt(gw, "items_with_goals")
		out.ItemsWithoutGoals = digestFirstInt(gw, "items_without_goals")
		out.ItemsParked = digestFirstInt(gw, "items_parked")
	} else if nested, ok := payload["alignment"].(map[string]any); ok {
		if gw, ok := nested["goal_work"].(map[string]any); ok {
			out.ItemsWithGoals = digestFirstInt(gw, "items_with_goals")
			out.ItemsWithoutGoals = digestFirstInt(gw, "items_without_goals")
			out.ItemsParked = digestFirstInt(gw, "items_parked")
		}
	}

	out.GapsCount = out.ItemsWithoutGoals
	if gaps, ok := payload["gaps"].([]any); ok && len(gaps) > out.GapsCount {
		out.GapsCount = len(gaps)
	}

	measuredTime := extractAlignmentMeasuredTime(payload, st.ModTime().UTC())
	out.MeasuredAt = measuredTime.UTC().Format(time.RFC3339)
	age := now.Sub(measuredTime)
	if age < 0 {
		age = 0
	}
	out.Age = age.Round(time.Second)
	out.Stale = age > DefaultAlignmentStaleTTL

	return out, nil
}

func extractAlignmentScore(payload map[string]any) float64 {
	if score, ok := digestFirstFloat(payload, "overall_alignment_score", "alignment_score"); ok {
		return score
	}
	if nested, ok := payload["alignment"].(map[string]any); ok {
		if score, ok := digestFirstFloat(nested, "alignment_score", "overall_alignment_score"); ok {
			return score
		}
	}
	return 0
}

func extractAlignmentMeasuredTime(payload map[string]any, fallback time.Time) time.Time {
	for _, key := range []string{"computed_at", "measured_at", "generated_at", "timestamp"} {
		if raw, ok := payload[key].(string); ok {
			if ts, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(raw)); err == nil {
				return ts.UTC()
			}
		}
	}
	return fallback.UTC()
}

func collectSearchROIDigest(projectRoot string, cutoff time.Time) (SearchROIDigest, []string) {
	logPath := interceptor.ComplianceLogPath(projectRoot)
	out := SearchROIDigest{
		SourcePath: logPath,
	}

	st, err := fileutil.Stat(logPath)
	if err != nil || st.IsDir() {
		return out, []string{
			fmt.Sprintf("search ROI compliance telemetry unavailable; inspect with `%s` once search activity is recorded",
				paths.CLIUsage("grep", "--roi"),
			),
		}
	}

	summary, err := interceptor.SummarizeComplianceSince(projectRoot, cutoff)
	if err != nil {
		return out, []string{fmt.Sprintf("search ROI compliance telemetry unreadable: %v", err)}
	}

	out.Available = true
	out.TotalInvocations = summary.TotalSearchInvocations
	out.CompliantCount = summary.ZgrepCompliantCount
	out.NonCompliantCount = summary.RawSearchNonCompliantCount
	out.ComplianceRatePct = roundPct(summary.ComplianceRatioPct)
	out.EstimatedTokensSaved = summary.EstimatedTokensSaved
	out.InterceptedByTool = summary.InterceptedByTool
	out.TopIntercepted = summary.TopIntercepted
	return out, nil
}

type digestUsageRecord struct {
	Timestamp        string  `json:"timestamp"`
	Provider         string  `json:"provider"`
	Model            string  `json:"model"`
	PromptTokens     int     `json:"prompt_tokens"`
	CompletionTokens int     `json:"completion_tokens"`
	TotalTokens      int     `json:"total_tokens"`
	CostUSD          float64 `json:"cost_usd"`
	Status           string  `json:"status"`
	Error            string  `json:"error"`
}

type llmSpendProviderKey struct {
	provider string
	model    string
}

func collectLLMSpendDigest(projectRoot string, cutoff time.Time) (LLMSpendDigest, []string) {
	ledgerPath := paths.LLMUsageLedgerPath(projectRoot)
	out := LLMSpendDigest{
		SourcePath: ledgerPath,
	}

	raw, err := fileutil.ReadFile(ledgerPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return out, []string{
				fmt.Sprintf("LLM spend ledger unavailable; run `%s` after agent executions record usage",
					paths.CLIUsage("agent", "usage"),
				),
			}
		}
		return out, []string{fmt.Sprintf("LLM spend ledger unreadable: %v", err)}
	}

	out.Available = true
	grouped := make(map[llmSpendProviderKey]*LLMSpendProviderStat)

	scanner := bufio.NewScanner(bytes.NewReader(raw))
	scanner.Buffer(make([]byte, 0, digestLedgerInitialScanBufBytes), digestLedgerMaxScanLineBytes)
	for scanner.Scan() {
		trimmed := strings.TrimSpace(scanner.Text())
		if trimmed == "" {
			continue
		}
		var rec digestUsageRecord
		if err := json.Unmarshal([]byte(trimmed), &rec); err != nil {
			out.MalformedLines++
			continue
		}
		if !cutoff.IsZero() {
			ts, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(rec.Timestamp))
			if err != nil || ts.Before(cutoff) {
				continue
			}
		}
		accumulateLLMSpendRecord(&out, grouped, rec)
	}
	if err := scanner.Err(); err != nil {
		return out, []string{fmt.Sprintf("LLM spend ledger scan error: %v", err)}
	}

	out.TotalCostUSD = roundDigestCostUSD(out.TotalCostUSD)
	if out.TotalRuns > 0 {
		out.ErrorRatePct = roundPct(float64(out.ErrorRuns) * 100.0 / float64(out.TotalRuns))
	}
	out.ByProviderModel = sortLLMSpendProviderStats(grouped)

	var warns []string
	if out.MalformedLines > 0 {
		warns = append(warns, fmt.Sprintf("LLM spend ledger skipped %d malformed JSONL line(s)", out.MalformedLines))
	}
	return out, warns
}

func accumulateLLMSpendRecord(out *LLMSpendDigest, grouped map[llmSpendProviderKey]*LLMSpendProviderStat, rec digestUsageRecord) {
	totalTokens := rec.TotalTokens
	if totalTokens == 0 && (rec.PromptTokens > 0 || rec.CompletionTokens > 0) {
		totalTokens = rec.PromptTokens + rec.CompletionTokens
	}

	isSuccess := isDigestUsageSuccess(rec)
	isErr := isDigestUsageError(rec)

	out.TotalRuns++
	if isSuccess {
		out.SuccessRuns++
	}
	if isErr {
		out.ErrorRuns++
	}
	out.PromptTokens += rec.PromptTokens
	out.CompletionTokens += rec.CompletionTokens
	out.TotalTokens += totalTokens
	out.TotalCostUSD += rec.CostUSD

	key := llmSpendProviderKey{
		provider: strings.TrimSpace(rec.Provider),
		model:    strings.TrimSpace(rec.Model),
	}
	bucket, ok := grouped[key]
	if !ok {
		bucket = &LLMSpendProviderStat{
			Provider: key.provider,
			Model:    key.model,
		}
		grouped[key] = bucket
	}
	bucket.TotalRuns++
	if isSuccess {
		bucket.SuccessRuns++
	}
	if isErr {
		bucket.ErrorRuns++
	}
	bucket.TotalTokens += totalTokens
	bucket.TotalCostUSD += rec.CostUSD
}

func sortLLMSpendProviderStats(grouped map[llmSpendProviderKey]*LLMSpendProviderStat) []LLMSpendProviderStat {
	if len(grouped) == 0 {
		return nil
	}
	stats := make([]LLMSpendProviderStat, 0, len(grouped))
	for _, bucket := range grouped {
		bucket.TotalCostUSD = roundDigestCostUSD(bucket.TotalCostUSD)
		stats = append(stats, *bucket)
	}
	sort.Slice(stats, func(i, j int) bool {
		if stats[i].TotalTokens != stats[j].TotalTokens {
			return stats[i].TotalTokens > stats[j].TotalTokens
		}
		if stats[i].Provider != stats[j].Provider {
			return stats[i].Provider < stats[j].Provider
		}
		return stats[i].Model < stats[j].Model
	})
	return stats
}

func evaluateDigestHealth(d *HealthDigest, warnings []string) (string, []string) {
	degradedSignals := 0
	attentionSignals := 0

	if !d.Alignment.Available {
		degradedSignals++
	} else {
		if d.Alignment.Stale {
			degradedSignals++
			warnings = append(warnings, fmt.Sprintf(
				"alignment snapshot is stale (age %s > %s); refresh with `%s`",
				d.Alignment.Age.Round(time.Minute),
				DefaultAlignmentStaleTTL,
				paths.CLIUsage("system", "align", "--format", "json", "-o", filepath.Join(paths.ProjectDataDir, AlignLatestRelPath)),
			))
		}
		if d.Alignment.Score < DefaultAlignmentAttentionMinScore {
			attentionSignals++
			warnings = append(warnings, fmt.Sprintf(
				"alignment score %.1f is critically below %.0f (%d unaligned gap(s))",
				d.Alignment.Score,
				DefaultAlignmentHealthyMinScore,
				d.Alignment.GapsCount,
			))
		} else if d.Alignment.Score < DefaultAlignmentHealthyMinScore {
			degradedSignals++
			warnings = append(warnings, fmt.Sprintf(
				"alignment score %.1f is below healthy threshold %.0f (%d unaligned gap(s))",
				d.Alignment.Score,
				DefaultAlignmentHealthyMinScore,
				d.Alignment.GapsCount,
			))
		}
	}

	if !d.SearchROI.Available {
		degradedSignals++
	} else if d.SearchROI.TotalInvocations > 0 && d.SearchROI.NonCompliantCount > 0 {
		if d.SearchROI.ComplianceRatePct < DefaultSearchComplianceAttentionPct {
			attentionSignals++
			warnings = append(warnings, fmt.Sprintf(
				"search ROI compliance %.1f%% is critically below %.0f%% (%d/%d compliant); inspect `%s`",
				d.SearchROI.ComplianceRatePct,
				DefaultSearchComplianceMinPct,
				d.SearchROI.CompliantCount,
				d.SearchROI.TotalInvocations,
				paths.CLIUsage("grep", "--roi", "--since", d.WindowLabel),
			))
		} else if d.SearchROI.ComplianceRatePct < DefaultSearchComplianceMinPct {
			degradedSignals++
			warnings = append(warnings, fmt.Sprintf(
				"search ROI compliance %.1f%% is below %.0f%% (%d/%d compliant); inspect `%s`",
				d.SearchROI.ComplianceRatePct,
				DefaultSearchComplianceMinPct,
				d.SearchROI.CompliantCount,
				d.SearchROI.TotalInvocations,
				paths.CLIUsage("grep", "--roi", "--since", d.WindowLabel),
			))
		}
	}

	if !d.LLMSpend.Available {
		degradedSignals++
	} else if d.LLMSpend.TotalRuns > 0 {
		if d.LLMSpend.ErrorRatePct > DefaultLLMErrorRateAttentionPct {
			attentionSignals++
			warnings = append(warnings, fmt.Sprintf(
				"LLM execution error rate %.1f%% is critically above %.0f%% (%d/%d failed runs)",
				d.LLMSpend.ErrorRatePct,
				DefaultLLMErrorRateWarnPct,
				d.LLMSpend.ErrorRuns,
				d.LLMSpend.TotalRuns,
			))
		} else if d.LLMSpend.ErrorRatePct > DefaultLLMErrorRateWarnPct {
			degradedSignals++
			warnings = append(warnings, fmt.Sprintf(
				"LLM execution error rate %.1f%% exceeds %.0f%% (%d/%d failed runs)",
				d.LLMSpend.ErrorRatePct,
				DefaultLLMErrorRateWarnPct,
				d.LLMSpend.ErrorRuns,
				d.LLMSpend.TotalRuns,
			))
		}
	}

	switch {
	case attentionSignals > 0:
		return HealthStatusAttention, warnings
	case degradedSignals >= 2 && (d.Alignment.Available || d.SearchROI.Available || d.LLMSpend.Available):
		return HealthStatusAttention, warnings
	case degradedSignals > 0:
		return HealthStatusDegraded, warnings
	default:
		return HealthStatusHealthy, warnings
	}
}

// FormatHealthDigestText renders a concise, deterministic human-readable executive summary.
func FormatHealthDigestText(d *HealthDigest) string {
	if d == nil {
		return ""
	}

	var b strings.Builder
	windowLabel := d.WindowLabel
	if windowLabel == "" {
		windowLabel = formatDigestWindowLabel(d.Window)
	}
	statusBadge := strings.ToUpper(strings.TrimSpace(d.OverallStatus))
	if statusBadge == "" {
		statusBadge = "UNKNOWN"
	}

	fmt.Fprintf(&b, "Workspace Health Digest [%s]\n", statusBadge)
	fmt.Fprintf(&b, "Window: %s | Generated: %s\n", windowLabel, d.GeneratedAt.UTC().Format(time.RFC3339))
	b.WriteString("\n")

	b.WriteString("1. Kernel Alignment\n")
	if !d.Alignment.Available {
		b.WriteString("   Status: unavailable\n")
	} else {
		freshness := "fresh"
		if d.Alignment.Stale {
			freshness = fmt.Sprintf("stale (%s old)", d.Alignment.Age.Round(time.Minute))
		}
		fmt.Fprintf(&b, "   Score:  %.1f / 100 (%s)\n", d.Alignment.Score, freshness)
		fmt.Fprintf(&b, "   Goals:  %d active | Aligned: %d | Gaps: %d\n",
			d.Alignment.GoalsCount, d.Alignment.ItemsWithGoals, d.Alignment.GapsCount)
		if d.Alignment.MeasuredAt != "" {
			fmt.Fprintf(&b, "   Cached: %s\n", d.Alignment.MeasuredAt)
		}
	}
	b.WriteString("\n")

	b.WriteString("2. Search ROI Compliance\n")
	if !d.SearchROI.Available {
		b.WriteString("   Status: unavailable\n")
	} else {
		fmt.Fprintf(&b, "   Compliance:   %.1f%% (%d/%d compliant, %d intercepted)\n",
			d.SearchROI.ComplianceRatePct,
			d.SearchROI.CompliantCount,
			d.SearchROI.TotalInvocations,
			d.SearchROI.NonCompliantCount)
		fmt.Fprintf(&b, "   Tokens Saved: ~%d\n", d.SearchROI.EstimatedTokensSaved)
		if len(d.SearchROI.TopIntercepted) > 0 {
			parts := make([]string, 0, len(d.SearchROI.TopIntercepted))
			for _, stat := range d.SearchROI.TopIntercepted {
				parts = append(parts, fmt.Sprintf("%s=%d", stat.Tool, stat.Count))
			}
			fmt.Fprintf(&b, "   Intercepted:  %s\n", strings.Join(parts, ", "))
		}
	}
	b.WriteString("\n")

	b.WriteString("3. Rolling LLM Spend\n")
	if !d.LLMSpend.Available {
		b.WriteString("   Status: unavailable\n")
	} else {
		fmt.Fprintf(&b, "   Spend:  $%.4f across %d run(s) (%d ok, %d error, %.1f%% error rate)\n",
			d.LLMSpend.TotalCostUSD,
			d.LLMSpend.TotalRuns,
			d.LLMSpend.SuccessRuns,
			d.LLMSpend.ErrorRuns,
			d.LLMSpend.ErrorRatePct)
		fmt.Fprintf(&b, "   Tokens: %d total (%d prompt, %d completion)\n",
			d.LLMSpend.TotalTokens,
			d.LLMSpend.PromptTokens,
			d.LLMSpend.CompletionTokens)
		if len(d.LLMSpend.ByProviderModel) > 0 {
			top := d.LLMSpend.ByProviderModel[0]
			fmt.Fprintf(&b, "   Top Model: %s/%s (%d tokens, $%.4f)\n",
				top.Provider, top.Model, top.TotalTokens, top.TotalCostUSD)
		}
	}

	if len(d.Warnings) > 0 {
		b.WriteString("\nWarnings:\n")
		for _, w := range d.Warnings {
			fmt.Fprintf(&b, " - %s\n", w)
		}
	}

	return b.String()
}

func isDigestUsageSuccess(rec digestUsageRecord) bool {
	if strings.TrimSpace(rec.Error) != "" {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(rec.Status)) {
	case "success", "ok", "completed":
		return true
	default:
		return false
	}
}

func isDigestUsageError(rec digestUsageRecord) bool {
	if strings.TrimSpace(rec.Error) != "" {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(rec.Status)) {
	case "failed", "error", "errored", "timeout":
		return true
	default:
		return false
	}
}

func resolveDigestNow(nowFn func() time.Time) time.Time {
	if nowFn != nil {
		return nowFn().UTC()
	}
	return time.Now().UTC()
}

func formatDigestWindowLabel(window time.Duration) string {
	switch {
	case window <= 0:
		return "24h"
	case window == 24*time.Hour:
		return "24h"
	case window%(24*time.Hour) == 0:
		return fmt.Sprintf("%dd", int(window/(24*time.Hour)))
	case window%time.Hour == 0:
		return fmt.Sprintf("%dh", int(window/time.Hour))
	default:
		return window.String()
	}
}

func digestFirstFloat(m map[string]any, keys ...string) (float64, bool) {
	for _, k := range keys {
		switch v := m[k].(type) {
		case float64:
			return v, true
		case float32:
			return float64(v), true
		case int:
			return float64(v), true
		case int64:
			return float64(v), true
		case json.Number:
			if f, err := v.Float64(); err == nil {
				return f, true
			}
		}
	}
	return 0, false
}

func digestFirstInt(m map[string]any, keys ...string) int {
	for _, k := range keys {
		switch v := m[k].(type) {
		case float64:
			return int(v)
		case int:
			return v
		case int64:
			return int(v)
		case json.Number:
			if i, err := v.Int64(); err == nil {
				return int(i)
			}
		}
	}
	return 0
}

func digestFirstString(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := m[k].(string); ok {
			if s := strings.TrimSpace(v); s != "" {
				return s
			}
		}
	}
	return ""
}

func roundPct(v float64) float64 {
	return math.Round(v*digestPctRoundFactor) / digestPctRoundFactor
}

func roundDigestCostUSD(v float64) float64 {
	return math.Round(v*digestCostRoundFactor) / digestCostRoundFactor
}
