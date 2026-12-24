package whatsnext

import (
	"bufio"
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	// DefaultLLMSpendWindow is the default rolling window for LLM spend telemetry in whats-next.
	DefaultLLMSpendWindow = 24 * time.Hour

	llmSpendInitialScanBufBytes = 64 * 1024   // 64 KiB
	maxLLMSpendScanLineBytes    = 1024 * 1024 // 1 MiB
	llmSpendCostRoundFactor     = 1e8
)

// LLMSpendSummary captures rolling-window LLM token and cost telemetry
// surfaced in zqk workflow whats-next.
type LLMSpendSummary struct {
	Window       string  `json:"window" yaml:"window"`
	Runs         int     `json:"runs" yaml:"runs"`
	ErrorRuns    int     `json:"error_runs" yaml:"error_runs"`
	TotalTokens  int     `json:"total_tokens" yaml:"total_tokens"`
	TotalCostUSD float64 `json:"total_cost_usd" yaml:"total_cost_usd"`
	TopModel     string  `json:"top_model,omitempty" yaml:"top_model,omitempty"`
}

// llmUsageLedgerEntry mirrors the JSONL schema written by pkg/swarm/usage_ledger.go
// without importing pkg/swarm (which imports pkg/workflow/whatsnext).
type llmUsageLedgerEntry struct {
	Timestamp        string  `json:"timestamp"`
	Model            string  `json:"model"`
	PromptTokens     int     `json:"prompt_tokens"`
	CompletionTokens int     `json:"completion_tokens"`
	TotalTokens      int     `json:"total_tokens"`
	CostUSD          float64 `json:"cost_usd"`
	Status           string  `json:"status"`
	Error            string  `json:"error"`
}

type modelSpendBucket struct {
	tokens int
	runs   int
}

// EvaluateLLMSpend evaluates rolling 24h LLM spend telemetry for projectRoot.
func EvaluateLLMSpend(projectRoot string) *LLMSpendSummary {
	return EvaluateLLMSpendWindow(projectRoot, DefaultLLMSpendWindow, time.Now().UTC())
}

// EvaluateLLMSpendWindow scans <projectRoot>/.zqk/state/llm_usage.jsonl for records
// within [now-window, now] and returns an aggregated LLMSpendSummary.
// Returns nil if projectRoot is empty, the ledger file is absent/unreadable/empty,
// or zero valid records fall within window.
func EvaluateLLMSpendWindow(projectRoot string, window time.Duration, now time.Time) *LLMSpendSummary {
	root := strings.TrimSpace(projectRoot)
	if root == "" {
		return nil
	}
	if window <= 0 {
		window = DefaultLLMSpendWindow
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}

	ledgerPath := paths.LLMUsageLedgerPath(root)
	if info, statErr := fileutil.Lstat(ledgerPath); statErr != nil || !info.Mode().IsRegular() {
		return nil
	}
	f, err := fileutil.OpenFile(ledgerPath, fileutil.O_RDONLY, 0)
	if err != nil {
		return nil
	}
	defer func() {
		if closeErr := f.Close(); closeErr != nil {
			logging.LogSwallowedError(closeErr)
		}
	}()

	cutoff := now.Add(-window)
	var (
		runs         int
		errorRuns    int
		totalTokens  int
		totalCostUSD float64
		byModel      = make(map[string]*modelSpendBucket)
	)

	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, llmSpendInitialScanBufBytes), maxLLMSpendScanLineBytes)
	for scanner.Scan() {
		trimmed := strings.TrimSpace(scanner.Text())
		if trimmed == "" {
			continue
		}
		var rec llmUsageLedgerEntry
		if err := json.Unmarshal([]byte(trimmed), &rec); err != nil {
			continue
		}
		ts, ok := parseLLMSpendTimestamp(rec.Timestamp)
		if !ok || ts.Before(cutoff) {
			continue
		}

		tokens := rec.TotalTokens
		if tokens < 0 {
			tokens = 0
		}
		if tokens == 0 && (rec.PromptTokens > 0 || rec.CompletionTokens > 0) {
			if rec.PromptTokens > 0 {
				tokens += rec.PromptTokens
			}
			if rec.CompletionTokens > 0 {
				tokens += rec.CompletionTokens
			}
		}

		runs++
		if isLLMSpendError(rec) {
			errorRuns++
		}
		totalTokens += tokens
		if !math.IsNaN(rec.CostUSD) && !math.IsInf(rec.CostUSD, 0) && rec.CostUSD > 0 {
			totalCostUSD += rec.CostUSD
		}

		if model := strings.TrimSpace(rec.Model); model != "" {
			bucket, exists := byModel[model]
			if !exists {
				bucket = &modelSpendBucket{}
				byModel[model] = bucket
			}
			bucket.tokens += tokens
			bucket.runs++
		}
	}
	if err := scanner.Err(); err != nil || runs == 0 {
		return nil
	}

	return &LLMSpendSummary{
		Window:       formatLLMSpendWindow(window),
		Runs:         runs,
		ErrorRuns:    errorRuns,
		TotalTokens:  totalTokens,
		TotalCostUSD: math.Round(totalCostUSD*llmSpendCostRoundFactor) / llmSpendCostRoundFactor,
		TopModel:     pickTopModel(byModel),
	}
}

func parseLLMSpendTimestamp(raw string) (time.Time, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return time.Time{}, false
	}
	ts, err := time.Parse(time.RFC3339Nano, trimmed)
	if err != nil {
		return time.Time{}, false
	}
	return ts, true
}

func isLLMSpendError(rec llmUsageLedgerEntry) bool {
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

func pickTopModel(byModel map[string]*modelSpendBucket) string {
	var (
		topModel  string
		topTokens int
		topRuns   int
	)
	for model, bucket := range byModel {
		if topModel == "" ||
			bucket.tokens > topTokens ||
			(bucket.tokens == topTokens && bucket.runs > topRuns) ||
			(bucket.tokens == topTokens && bucket.runs == topRuns && model < topModel) {
			topModel = model
			topTokens = bucket.tokens
			topRuns = bucket.runs
		}
	}
	return topModel
}

func formatLLMSpendWindow(window time.Duration) string {
	if window >= time.Hour && window%time.Hour == 0 {
		return fmt.Sprintf("%dh", int(window/time.Hour))
	}
	if window >= time.Minute && window%time.Minute == 0 {
		return fmt.Sprintf("%dm", int(window/time.Minute))
	}
	return window.String()
}
