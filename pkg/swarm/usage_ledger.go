package swarm

import (
	"bufio"
	"bytes"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	// DefaultUsageRecentLimit is the default maximum number of recent usage records
	// included in a UsageSummary.
	DefaultUsageRecentLimit = 20

	// BudgetStatusOK indicates LLM spend is within configured warning and maximum thresholds.
	BudgetStatusOK = "ok"
	// BudgetStatusWarn indicates LLM spend met or exceeded the warning threshold without exceeding the max cap.
	BudgetStatusWarn = "warn"
	// BudgetStatusExceeded indicates LLM spend exceeded the configured maximum USD cap.
	BudgetStatusExceeded = "exceeded"
	// BudgetStatusUnpriced indicates token spend was recorded without known pricing rates,
	// so USD budget compliance cannot be confirmed as OK.
	BudgetStatusUnpriced = "unpriced"

	// UnassignedPlanLabel is the rollup bucket name for usage records without a plan or BLI reference.
	UnassignedPlanLabel = "(unassigned)"

	// UsageModelTierHeavy is the canonical heavy model tier rollup bucket.
	UsageModelTierHeavy = "heavy"
	// UsageModelTierStandard is the canonical standard model tier rollup bucket.
	UsageModelTierStandard = "standard"
	// UsageModelTierFast is the canonical fast model tier rollup bucket.
	UsageModelTierFast = "fast"
	// UsageModelTierUnspecified is the fallback rollup bucket when no recognized model_tier is present.
	UsageModelTierUnspecified = "unspecified"

	usageLedgerInitialScanBufBytes = 64 * 1024   // 64 KiB
	maxUsageLedgerScanLineBytes    = 1024 * 1024 // 1 MiB
	hoursPerDay                    = 24
	daysPerWeek                    = 7
	daysPerMonth                   = 30
	costUSDRoundFactor             = 1e8
	percentRoundFactor             = 100
	latencyMSRoundFactor           = 100
	csvFormulaEscapePrefix         = "'"
	csvFormulaTriggerChars         = "=+-@\t\r"
)

var (
	usageLedgerMu              sync.Mutex
	reResolvedModelRoutingTier = regexp.MustCompile(`(?i)\btier\s*=\s*([a-z0-9_-]+)`)
)

// UsageRecord captures LLM token consumption and cost telemetry for an agent execution.
type UsageRecord struct {
	Timestamp            string  `json:"timestamp" yaml:"timestamp"`
	ExecutionID          string  `json:"execution_id,omitempty" yaml:"execution_id,omitempty"`
	MessageID            string  `json:"message_id,omitempty" yaml:"message_id,omitempty"`
	Day                  string  `json:"day,omitempty" yaml:"day,omitempty"`
	SessionID            string  `json:"session_id,omitempty" yaml:"session_id,omitempty"`
	Scope                string  `json:"scope,omitempty" yaml:"scope,omitempty"`
	AgentType            string  `json:"agent_type,omitempty" yaml:"agent_type,omitempty"`
	Persona              string  `json:"persona,omitempty" yaml:"persona,omitempty"`
	ContextHash          string  `json:"context_hash,omitempty" yaml:"context_hash,omitempty"`
	KernelObjectID       string  `json:"kernel_object_id,omitempty" yaml:"kernel_object_id,omitempty"`
	Vendor               string  `json:"vendor,omitempty" yaml:"vendor,omitempty"`
	TaskID               string  `json:"task_id,omitempty" yaml:"task_id,omitempty"`
	PlanID               string  `json:"plan_id,omitempty" yaml:"plan_id,omitempty"`
	BLIID                string  `json:"bli_id,omitempty" yaml:"bli_id,omitempty"`
	Provider             string  `json:"provider" yaml:"provider"`
	Model                string  `json:"model" yaml:"model"`
	ModelTier            string  `json:"model_tier,omitempty" yaml:"model_tier,omitempty"`
	ResolvedModelRouting string  `json:"resolved_model_routing,omitempty" yaml:"resolved_model_routing,omitempty"`
	LatencyMS            float64 `json:"latency_ms,omitempty" yaml:"latency_ms,omitempty"`
	BaseURL              string  `json:"base_url,omitempty" yaml:"base_url,omitempty"`
	PromptTokens         int     `json:"prompt_tokens" yaml:"prompt_tokens"`
	CompletionTokens     int     `json:"completion_tokens" yaml:"completion_tokens"`
	CacheCreationTokens  int     `json:"cache_creation_input_tokens,omitempty" yaml:"cache_creation_input_tokens,omitempty"`
	CacheReadTokens      int     `json:"cache_read_input_tokens,omitempty" yaml:"cache_read_input_tokens,omitempty"`
	TotalTokens          int     `json:"total_tokens" yaml:"total_tokens"`
	CostUSD              float64 `json:"cost_usd" yaml:"cost_usd"`
	Status               string  `json:"status" yaml:"status"`
	Error                string  `json:"error,omitempty" yaml:"error,omitempty"`
}

// UsageFilter scopes queries over the LLM usage ledger.
type UsageFilter struct {
	Since     time.Duration
	Now       time.Time
	TaskID    string
	Provider  string
	Model     string
	ModelTier string
	Status    string
	Scope     string
	Persona   string
	Day       string
}

// UsageQueryResult contains filtered usage records and ledger parse diagnostics.
type UsageQueryResult struct {
	Records        []UsageRecord
	MalformedLines int
	LedgerPath     string
	LedgerExists   bool
}

// ProviderModelUsage aggregates LLM token, cost, and run metrics for a single provider/model pair.
type ProviderModelUsage struct {
	Provider            string  `json:"provider" yaml:"provider"`
	Model               string  `json:"model" yaml:"model"`
	TotalRuns           int     `json:"total_runs" yaml:"total_runs"`
	SuccessRuns         int     `json:"success_runs" yaml:"success_runs"`
	ErrorRuns           int     `json:"error_runs" yaml:"error_runs"`
	PromptTokens        int     `json:"prompt_tokens" yaml:"prompt_tokens"`
	CompletionTokens    int     `json:"completion_tokens" yaml:"completion_tokens"`
	CacheCreationTokens int     `json:"cache_creation_input_tokens,omitempty" yaml:"cache_creation_input_tokens,omitempty"`
	CacheReadTokens     int     `json:"cache_read_input_tokens,omitempty" yaml:"cache_read_input_tokens,omitempty"`
	TotalTokens         int     `json:"total_tokens" yaml:"total_tokens"`
	TotalCostUSD        float64 `json:"total_cost_usd" yaml:"total_cost_usd"`
}

// BudgetEvaluation captures threshold evaluation results against a UsageSummary's total cost.
type BudgetEvaluation struct {
	MaxCostUSD     float64 `json:"max_cost_usd,omitempty" yaml:"max_cost_usd,omitempty"`
	WarnCostUSD    float64 `json:"warn_cost_usd,omitempty" yaml:"warn_cost_usd,omitempty"`
	ActualCostUSD  float64 `json:"actual_cost_usd" yaml:"actual_cost_usd"`
	UnpricedRuns   int     `json:"unpriced_runs,omitempty" yaml:"unpriced_runs,omitempty"`
	UnpricedTokens int64   `json:"unpriced_tokens,omitempty" yaml:"unpriced_tokens,omitempty"`
	Status         string  `json:"status" yaml:"status"`
	Exceeded       bool    `json:"exceeded" yaml:"exceeded"`
	Warning        bool    `json:"warning" yaml:"warning"`
	PercentOfMax   float64 `json:"percent_of_max,omitempty" yaml:"percent_of_max,omitempty"`
	Message        string  `json:"message" yaml:"message"`
}

// TokenBudgetEvaluation captures threshold evaluation results against a UsageSummary's total token count.
type TokenBudgetEvaluation struct {
	MaxTokens    int64   `json:"max_tokens,omitempty" yaml:"max_tokens,omitempty"`
	WarnTokens   int64   `json:"warn_tokens,omitempty" yaml:"warn_tokens,omitempty"`
	ActualTokens int64   `json:"actual_tokens" yaml:"actual_tokens"`
	Status       string  `json:"status" yaml:"status"`
	Exceeded     bool    `json:"exceeded" yaml:"exceeded"`
	Warning      bool    `json:"warning" yaml:"warning"`
	PercentOfMax float64 `json:"percent_of_max,omitempty" yaml:"percent_of_max,omitempty"`
	Message      string  `json:"message" yaml:"message"`
}

// PeriodUsageRollup aggregates LLM token consumption and cost for a single calendar period (day or month).
type PeriodUsageRollup struct {
	Period              string  `json:"period" yaml:"period"`
	Runs                int     `json:"runs" yaml:"runs"`
	PromptTokens        int64   `json:"prompt_tokens" yaml:"prompt_tokens"`
	CompletionTokens    int64   `json:"completion_tokens" yaml:"completion_tokens"`
	CacheCreationTokens int64   `json:"cache_creation_input_tokens,omitempty" yaml:"cache_creation_input_tokens,omitempty"`
	CacheReadTokens     int64   `json:"cache_read_input_tokens,omitempty" yaml:"cache_read_input_tokens,omitempty"`
	TotalTokens         int64   `json:"total_tokens" yaml:"total_tokens"`
	CostUSD             float64 `json:"cost_usd" yaml:"cost_usd"`
}

// DimensionUsageRollup aggregates LLM token consumption and cost for a single categorical dimension (scope, persona/agent_type).
type DimensionUsageRollup struct {
	Key                 string  `json:"key" yaml:"key"`
	Runs                int     `json:"runs" yaml:"runs"`
	PromptTokens        int64   `json:"prompt_tokens" yaml:"prompt_tokens"`
	CompletionTokens    int64   `json:"completion_tokens" yaml:"completion_tokens"`
	CacheCreationTokens int64   `json:"cache_creation_input_tokens,omitempty" yaml:"cache_creation_input_tokens,omitempty"`
	CacheReadTokens     int64   `json:"cache_read_input_tokens,omitempty" yaml:"cache_read_input_tokens,omitempty"`
	TotalTokens         int64   `json:"total_tokens" yaml:"total_tokens"`
	CostUSD             float64 `json:"cost_usd" yaml:"cost_usd"`
}

// ProjectToDateRollup aggregates cumulative usage across all recorded days in the query window.
type ProjectToDateRollup struct {
	FirstDay            string  `json:"first_day,omitempty" yaml:"first_day,omitempty"`
	LastDay             string  `json:"last_day,omitempty" yaml:"last_day,omitempty"`
	Days                int     `json:"days" yaml:"days"`
	Runs                int     `json:"runs" yaml:"runs"`
	PromptTokens        int64   `json:"prompt_tokens" yaml:"prompt_tokens"`
	CompletionTokens    int64   `json:"completion_tokens" yaml:"completion_tokens"`
	CacheCreationTokens int64   `json:"cache_creation_input_tokens,omitempty" yaml:"cache_creation_input_tokens,omitempty"`
	CacheReadTokens     int64   `json:"cache_read_input_tokens,omitempty" yaml:"cache_read_input_tokens,omitempty"`
	TotalTokens         int64   `json:"total_tokens" yaml:"total_tokens"`
	CostUSD             float64 `json:"cost_usd" yaml:"cost_usd"`
}

// PlanUsageRollup aggregates LLM token consumption, cost, and error metrics for a single priority plan or BLI.
type PlanUsageRollup struct {
	PlanID      string  `json:"plan_id" yaml:"plan_id"`
	Calls       int     `json:"calls" yaml:"calls"`
	ErrorCalls  int     `json:"error_calls" yaml:"error_calls"`
	TotalTokens int64   `json:"total_tokens" yaml:"total_tokens"`
	CostUSD     float64 `json:"cost_usd" yaml:"cost_usd"`
	SharePct    float64 `json:"share_pct" yaml:"share_pct"`
}

// BurnRateProjection extrapolates observed LLM spend and token velocity over daily, weekly, and 30-day horizons.
type BurnRateProjection struct {
	WindowHours    float64 `json:"window_hours" yaml:"window_hours"`
	DailyCostUSD   float64 `json:"daily_cost_usd" yaml:"daily_cost_usd"`
	WeeklyCostUSD  float64 `json:"weekly_cost_usd" yaml:"weekly_cost_usd"`
	MonthlyCostUSD float64 `json:"monthly_cost_usd" yaml:"monthly_cost_usd"`
	DailyTokens    int64   `json:"daily_tokens" yaml:"daily_tokens"`
}

// ModelTierUsageRollup aggregates resolved_model_routing hit rates, p50/p95 latency,
// token consumption, and cost telemetry for a single canonical model_tier bucket
// (heavy, standard, fast, or unspecified).
type ModelTierUsageRollup struct {
	ModelTier            string  `json:"model_tier" yaml:"model_tier"`
	Runs                 int     `json:"runs" yaml:"runs"`
	SuccessRuns          int     `json:"success_runs" yaml:"success_runs"`
	ErrorRuns            int     `json:"error_runs" yaml:"error_runs"`
	ResolvedRoutingCount int     `json:"resolved_routing_count" yaml:"resolved_routing_count"`
	RoutingHitRatePct    float64 `json:"routing_hit_rate_pct" yaml:"routing_hit_rate_pct"`
	LatencySamples       int     `json:"latency_samples,omitempty" yaml:"latency_samples,omitempty"`
	P50LatencyMS         float64 `json:"p50_latency_ms" yaml:"p50_latency_ms"`
	P95LatencyMS         float64 `json:"p95_latency_ms" yaml:"p95_latency_ms"`
	PromptTokens         int64   `json:"prompt_tokens" yaml:"prompt_tokens"`
	CompletionTokens     int64   `json:"completion_tokens" yaml:"completion_tokens"`
	CacheCreationTokens  int64   `json:"cache_creation_input_tokens,omitempty" yaml:"cache_creation_input_tokens,omitempty"`
	CacheReadTokens      int64   `json:"cache_read_input_tokens,omitempty" yaml:"cache_read_input_tokens,omitempty"`
	TotalTokens          int64   `json:"total_tokens" yaml:"total_tokens"`
	CostUSD              float64 `json:"cost_usd" yaml:"cost_usd"`
	SharePct             float64 `json:"share_pct" yaml:"share_pct"`
}

// ModelRoutingSummary aggregates overall resolved_model_routing hit rate and latency percentiles
// across all summarized usage records.
type ModelRoutingSummary struct {
	TotalRuns            int     `json:"total_runs" yaml:"total_runs"`
	ResolvedRoutingCount int     `json:"resolved_routing_count" yaml:"resolved_routing_count"`
	RoutingHitRatePct    float64 `json:"routing_hit_rate_pct" yaml:"routing_hit_rate_pct"`
	LatencySamples       int     `json:"latency_samples,omitempty" yaml:"latency_samples,omitempty"`
	P50LatencyMS         float64 `json:"p50_latency_ms" yaml:"p50_latency_ms"`
	P95LatencyMS         float64 `json:"p95_latency_ms" yaml:"p95_latency_ms"`
}

// UsageSummary captures aggregated LLM token, cost, and error analytics.
type UsageSummary struct {
	TotalRuns           int                    `json:"total_runs" yaml:"total_runs"`
	SuccessRuns         int                    `json:"success_runs" yaml:"success_runs"`
	ErrorRuns           int                    `json:"error_runs" yaml:"error_runs"`
	PromptTokens        int                    `json:"prompt_tokens" yaml:"prompt_tokens"`
	CompletionTokens    int                    `json:"completion_tokens" yaml:"completion_tokens"`
	CacheCreationTokens int                    `json:"cache_creation_input_tokens,omitempty" yaml:"cache_creation_input_tokens,omitempty"`
	CacheReadTokens     int                    `json:"cache_read_input_tokens,omitempty" yaml:"cache_read_input_tokens,omitempty"`
	TotalTokens         int                    `json:"total_tokens" yaml:"total_tokens"`
	TotalCostUSD        float64                `json:"total_cost_usd" yaml:"total_cost_usd"`
	UnpricedRuns        int                    `json:"unpriced_runs,omitempty" yaml:"unpriced_runs,omitempty"`
	UnpricedTokens      int64                  `json:"unpriced_tokens,omitempty" yaml:"unpriced_tokens,omitempty"`
	MalformedLines      int                    `json:"malformed_lines,omitempty" yaml:"malformed_lines,omitempty"`
	Budget              *BudgetEvaluation      `json:"budget,omitempty" yaml:"budget,omitempty"`
	TokenBudget         *TokenBudgetEvaluation `json:"token_budget,omitempty" yaml:"token_budget,omitempty"`
	ProjectToDate       *ProjectToDateRollup   `json:"project_to_date,omitempty" yaml:"project_to_date,omitempty"`
	ModelRouting        *ModelRoutingSummary   `json:"model_routing,omitempty" yaml:"model_routing,omitempty"`
	ByDay               []PeriodUsageRollup    `json:"by_day,omitempty" yaml:"by_day,omitempty"`
	ByMonth             []PeriodUsageRollup    `json:"by_month,omitempty" yaml:"by_month,omitempty"`
	ByScope             []DimensionUsageRollup `json:"by_scope,omitempty" yaml:"by_scope,omitempty"`
	ByPersona           []DimensionUsageRollup `json:"by_persona,omitempty" yaml:"by_persona,omitempty"`
	ByPlan              []PlanUsageRollup      `json:"by_plan,omitempty" yaml:"by_plan,omitempty"`
	ByModelTier         []ModelTierUsageRollup `json:"by_model_tier,omitempty" yaml:"by_model_tier,omitempty"`
	BurnRate            *BurnRateProjection    `json:"burn_rate,omitempty" yaml:"burn_rate,omitempty"`
	ByProviderModel     []ProviderModelUsage   `json:"by_provider_model" yaml:"by_provider_model"`
	Recent              []UsageRecord          `json:"recent" yaml:"recent"`
}

// AppendUsageRecord persists a single UsageRecord as a JSONL entry under
// <projectRoot>/.zqk/state/llm_usage.jsonl.
func AppendUsageRecord(projectRoot string, rec UsageRecord) error {
	root := strings.TrimSpace(projectRoot)
	if root == "" {
		return errfmt.Errorf("project root is required to persist LLM usage record")
	}
	if strings.TrimSpace(rec.Timestamp) == "" {
		rec.Timestamp = time.Now().UTC().Format(time.RFC3339)
	}
	if rec.TotalTokens == 0 {
		rec.TotalTokens = recordTotalTokens(rec)
	}

	ledgerPath := paths.LLMUsageLedgerPath(root)
	usageLedgerMu.Lock()
	defer usageLedgerMu.Unlock()

	return appendUsageRecordsLocked(ledgerPath, []UsageRecord{rec})
}

// ReadUsageRecords loads all persisted UsageRecord entries from
// <projectRoot>/.zqk/state/llm_usage.jsonl. Returns nil, nil if no ledger exists yet.
func ReadUsageRecords(projectRoot string) ([]UsageRecord, error) {
	root := strings.TrimSpace(projectRoot)
	if root == "" {
		return nil, errfmt.Errorf("project root is required to read LLM usage records")
	}
	ledgerPath := paths.LLMUsageLedgerPath(root)
	raw, err := fileutil.ReadFile(ledgerPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, errfmt.Newf("read LLM usage ledger").Wrap(err)
	}

	const maxUsageLedgerLineBytes = 4 * 1024 * 1024
	var records []UsageRecord
	scanner := bufio.NewScanner(bytes.NewReader(raw))
	scanner.Buffer(make([]byte, 0, usageLedgerInitialScanBufBytes), maxUsageLedgerLineBytes)
	for scanner.Scan() {
		trimmed := strings.TrimSpace(scanner.Text())
		if trimmed == "" {
			continue
		}
		var rec UsageRecord
		if err := json.Unmarshal([]byte(trimmed), &rec); err != nil {
			return nil, errfmt.Newf("decode LLM usage record").Wrap(err)
		}
		records = append(records, rec)
	}
	if err := scanner.Err(); err != nil {
		return nil, errfmt.Newf("scan LLM usage ledger").Wrap(err)
	}
	return records, nil
}

// ParseUsageDuration parses a duration string supporting standard Go durations (e.g. "15m", "24h")
// as well as day suffixes (e.g. "7d", "1d12h"). An empty string returns 0, nil.
func ParseUsageDuration(raw string) (time.Duration, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return 0, nil
	}

	if dIdx := strings.IndexAny(trimmed, "dD"); dIdx > 0 {
		daysPart := trimmed[:dIdx]
		restPart := trimmed[dIdx+1:]
		days, err := strconv.Atoi(daysPart)
		if err != nil {
			return 0, errfmt.Errorf("invalid duration %q: %v", raw, err)
		}
		if days < 0 {
			return 0, errfmt.Errorf("duration must be positive, got %q", raw)
		}
		const maxSafeDays = int(math.MaxInt64 / int64(hoursPerDay*time.Hour))
		if days > maxSafeDays {
			return 0, errfmt.Errorf("duration %q overflows maximum supported range", raw)
		}
		total := time.Duration(days) * hoursPerDay * time.Hour
		if restPart != "" {
			restDur, err := time.ParseDuration(restPart)
			if err != nil {
				return 0, errfmt.Errorf("invalid duration %q: %v", raw, err)
			}
			if restDur < 0 {
				return 0, errfmt.Errorf("duration must be positive, got %q", raw)
			}
			if total > math.MaxInt64-restDur {
				return 0, errfmt.Errorf("duration %q overflows maximum supported range", raw)
			}
			total += restDur
		}
		if total <= 0 {
			return 0, errfmt.Errorf("duration must be positive, got %q", raw)
		}
		return total, nil
	}

	dur, err := time.ParseDuration(trimmed)
	if err != nil {
		return 0, errfmt.Errorf("invalid duration %q: %v", raw, err)
	}
	if dur <= 0 {
		return 0, errfmt.Errorf("duration must be positive, got %q", raw)
	}
	return dur, nil
}

// QueryUsageLedger reads and filters records from <projectRoot>/.zqk/state/llm_usage.jsonl.
// Missing ledger files return an empty result with nil error. Blank lines are skipped and
// malformed JSONL lines are counted in MalformedLines rather than aborting the query.
func QueryUsageLedger(projectRoot string, filter UsageFilter) (UsageQueryResult, error) {
	root := strings.TrimSpace(projectRoot)
	if root == "" {
		return UsageQueryResult{}, errfmt.Errorf("project root is required to query LLM usage ledger")
	}

	ledgerPath := paths.LLMUsageLedgerPath(root)
	res := UsageQueryResult{
		Records:    make([]UsageRecord, 0),
		LedgerPath: ledgerPath,
	}

	raw, err := fileutil.ReadFile(ledgerPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return res, nil
		}
		return UsageQueryResult{}, errfmt.Newf("read LLM usage ledger").Wrap(err)
	}
	res.LedgerExists = true

	var cutoff time.Time
	if filter.Since > 0 {
		now := filter.Now
		if now.IsZero() {
			now = time.Now().UTC()
		}
		cutoff = now.Add(-filter.Since)
	}

	scanner := bufio.NewScanner(bytes.NewReader(raw))
	scanner.Buffer(make([]byte, 0, usageLedgerInitialScanBufBytes), maxUsageLedgerScanLineBytes)
	for scanner.Scan() {
		trimmed := strings.TrimSpace(scanner.Text())
		if trimmed == "" {
			continue
		}
		var rec UsageRecord
		if err := json.Unmarshal([]byte(trimmed), &rec); err != nil {
			res.MalformedLines++
			continue
		}
		if !matchesUsageFilter(rec, filter, cutoff) {
			continue
		}
		res.Records = append(res.Records, rec)
	}
	if err := scanner.Err(); err != nil {
		return UsageQueryResult{}, errfmt.Newf("scan LLM usage ledger").Wrap(err)
	}
	return res, nil
}

// ReadUsageLedger loads filtered UsageRecord entries from <projectRoot>/.zqk/state/llm_usage.jsonl.
// Missing ledger files return an empty slice and nil error; malformed JSONL lines are skipped.
func ReadUsageLedger(projectRoot string, filter UsageFilter) ([]UsageRecord, error) {
	res, err := QueryUsageLedger(projectRoot, filter)
	if err != nil {
		return nil, err
	}
	return res.Records, nil
}

func matchesUsageFilter(rec UsageRecord, filter UsageFilter, cutoff time.Time) bool {
	if !cutoff.IsZero() {
		ts, ok := parseUsageTimestamp(rec.Timestamp)
		if !ok || ts.Before(cutoff) {
			return false
		}
	}
	if want := strings.TrimSpace(filter.TaskID); want != "" {
		if !strings.EqualFold(strings.TrimSpace(rec.TaskID), want) {
			return false
		}
	}
	if want := strings.TrimSpace(filter.Provider); want != "" {
		if !strings.EqualFold(strings.TrimSpace(rec.Provider), want) {
			return false
		}
	}
	if want := strings.TrimSpace(filter.Model); want != "" {
		if !strings.EqualFold(strings.TrimSpace(rec.Model), want) {
			return false
		}
	}
	if want := strings.TrimSpace(filter.ModelTier); want != "" {
		wantTier, ok := normalizeUsageModelTier(want)
		if !ok {
			if strings.EqualFold(want, UsageModelTierUnspecified) {
				wantTier = UsageModelTierUnspecified
			} else {
				wantTier = strings.ToLower(want)
			}
		}
		if !strings.EqualFold(resolveUsageModelTier(rec), wantTier) {
			return false
		}
	}
	if want := strings.TrimSpace(filter.Status); want != "" {
		if !strings.EqualFold(strings.TrimSpace(rec.Status), want) {
			return false
		}
	}
	if want := strings.TrimSpace(filter.Scope); want != "" {
		if !strings.EqualFold(resolveUsageScope(rec), want) {
			return false
		}
	}
	if want := strings.TrimSpace(filter.Persona); want != "" {
		persona := strings.TrimSpace(rec.Persona)
		agentType := strings.TrimSpace(rec.AgentType)
		if !strings.EqualFold(persona, want) && !strings.EqualFold(agentType, want) {
			return false
		}
	}
	if want := strings.TrimSpace(filter.Day); want != "" {
		if resolveUsageDay(rec) != want {
			return false
		}
	}
	return true
}

func recordTotalTokens(rec UsageRecord) int {
	if rec.TotalTokens > 0 {
		return rec.TotalTokens
	}
	return rec.PromptTokens + rec.CompletionTokens + rec.CacheCreationTokens + rec.CacheReadTokens
}

func resolveUsageDay(rec UsageRecord) string {
	if d := strings.TrimSpace(rec.Day); d != "" {
		return d
	}
	if ts, ok := parseUsageTimestamp(rec.Timestamp); ok {
		return ts.UTC().Format("2006-01-02")
	}
	return ""
}

func resolveUsageScope(rec UsageRecord) string {
	if s := strings.TrimSpace(rec.Scope); s != "" {
		return strings.ToLower(s)
	}
	return UsageScopeDirect
}

func resolveUsagePersonaLabel(rec UsageRecord) string {
	if p := strings.TrimSpace(rec.Persona); p != "" {
		return p
	}
	if a := strings.TrimSpace(rec.AgentType); a != "" {
		return a
	}
	if resolveUsageScope(rec) == UsageScopeMain {
		return UsageScopeMain
	}
	return "(unassigned)"
}

func parseUsageTimestamp(raw string) (time.Time, bool) {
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

// SummarizeUsage computes totals, deterministic provider/model rollups, and up to
// DefaultUsageRecentLimit most recent records.
func SummarizeUsage(records []UsageRecord) UsageSummary {
	return SummarizeUsageWithLimit(records, DefaultUsageRecentLimit)
}

type providerModelKey struct {
	provider string
	model    string
}

// SummarizeUsageWithLimit computes totals, deterministic provider/model rollups, and up to
// recentLimit most recent records (0 omits recent records).
func SummarizeUsageWithLimit(records []UsageRecord, recentLimit int) UsageSummary {
	summary := UsageSummary{
		ByProviderModel: make([]ProviderModelUsage, 0),
		Recent:          make([]UsageRecord, 0),
	}
	if len(records) == 0 {
		return summary
	}

	grouped := make(map[providerModelKey]*ProviderModelUsage)
	for _, rec := range records {
		accumulateUsageRecord(&summary, grouped, rec)
	}

	summary.TotalCostUSD = roundCostUSD(summary.TotalCostUSD)
	populateUsageRollups(&summary, records)
	summary.ByProviderModel = sortProviderModelUsage(grouped)
	if recentLimit > 0 {
		summary.Recent = selectRecentUsageRecords(records, recentLimit)
	}

	return summary
}

func accumulateUsageRecord(summary *UsageSummary, grouped map[providerModelKey]*ProviderModelUsage, rec UsageRecord) {
	totalTokens := recordTotalTokens(rec)
	isSuccess := isUsageSuccess(rec)
	isError := isUsageError(rec)

	summary.TotalRuns++
	if isSuccess {
		summary.SuccessRuns++
	}
	if isError {
		summary.ErrorRuns++
	}
	summary.PromptTokens += rec.PromptTokens
	summary.CompletionTokens += rec.CompletionTokens
	summary.CacheCreationTokens += rec.CacheCreationTokens
	summary.CacheReadTokens += rec.CacheReadTokens
	summary.TotalTokens += totalTokens
	summary.TotalCostUSD += rec.CostUSD
	if isUsageRecordUnpriced(rec, totalTokens) {
		summary.UnpricedRuns++
		summary.UnpricedTokens += int64(totalTokens)
	}

	key := providerModelKey{
		provider: strings.TrimSpace(rec.Provider),
		model:    strings.TrimSpace(rec.Model),
	}
	bucket, exists := grouped[key]
	if !exists {
		bucket = &ProviderModelUsage{
			Provider: key.provider,
			Model:    key.model,
		}
		grouped[key] = bucket
	}
	bucket.TotalRuns++
	if isSuccess {
		bucket.SuccessRuns++
	}
	if isError {
		bucket.ErrorRuns++
	}
	bucket.PromptTokens += rec.PromptTokens
	bucket.CompletionTokens += rec.CompletionTokens
	bucket.CacheCreationTokens += rec.CacheCreationTokens
	bucket.CacheReadTokens += rec.CacheReadTokens
	bucket.TotalTokens += totalTokens
	bucket.TotalCostUSD += rec.CostUSD
}

func sortProviderModelUsage(grouped map[providerModelKey]*ProviderModelUsage) []ProviderModelUsage {
	byPM := make([]ProviderModelUsage, 0, len(grouped))
	for _, bucket := range grouped {
		bucket.TotalCostUSD = roundCostUSD(bucket.TotalCostUSD)
		byPM = append(byPM, *bucket)
	}
	sort.Slice(byPM, func(i, j int) bool {
		if byPM[i].TotalTokens != byPM[j].TotalTokens {
			return byPM[i].TotalTokens > byPM[j].TotalTokens
		}
		if byPM[i].Provider != byPM[j].Provider {
			return byPM[i].Provider < byPM[j].Provider
		}
		return byPM[i].Model < byPM[j].Model
	})
	return byPM
}

func selectRecentUsageRecords(records []UsageRecord, recentLimit int) []UsageRecord {
	type indexedRecord struct {
		idx int
		ts  time.Time
		ok  bool
		rec UsageRecord
	}
	ordered := make([]indexedRecord, len(records))
	for i, rec := range records {
		ts, ok := parseUsageTimestamp(rec.Timestamp)
		ordered[i] = indexedRecord{idx: i, ts: ts, ok: ok, rec: rec}
	}
	sort.SliceStable(ordered, func(i, j int) bool {
		if ordered[i].ok && ordered[j].ok && !ordered[i].ts.Equal(ordered[j].ts) {
			return ordered[i].ts.After(ordered[j].ts)
		}
		if ordered[i].ok != ordered[j].ok {
			return ordered[i].ok
		}
		return ordered[i].idx > ordered[j].idx
	})
	capLen := min(recentLimit, len(ordered))
	recent := make([]UsageRecord, 0, capLen)
	for i := 0; i < capLen; i++ {
		recent = append(recent, ordered[i].rec)
	}
	return recent
}

func isUsageSuccess(rec UsageRecord) bool {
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

func isUsageError(rec UsageRecord) bool {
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

func isUsageRecordUnpriced(rec UsageRecord, totalTokens int) bool {
	if totalTokens <= 0 {
		return false
	}
	return math.IsNaN(rec.CostUSD) || math.IsInf(rec.CostUSD, 0) || rec.CostUSD <= 0
}

// ValidateUsageBudgetThresholds rejects negative, NaN, or infinite USD budget thresholds fail-closed.
func ValidateUsageBudgetThresholds(maxCostUSD, warnCostUSD float64) error {
	if math.IsNaN(maxCostUSD) || math.IsInf(maxCostUSD, 0) || maxCostUSD < 0 {
		return errfmt.Errorf("max-cost-usd must be a finite number >= 0, got %v", maxCostUSD)
	}
	if math.IsNaN(warnCostUSD) || math.IsInf(warnCostUSD, 0) || warnCostUSD < 0 {
		return errfmt.Errorf("budget-warn must be a finite number >= 0, got %v", warnCostUSD)
	}
	return nil
}

// EvaluateUsageBudget evaluates summary.TotalCostUSD against optional max and warning USD thresholds.
// Returns nil, nil when both thresholds are 0 (disabled). Negative, NaN, or infinite thresholds fail closed.
// When unpriced token spend is present, status is never reported as OK; it reports BudgetStatusUnpriced
// unless known priced spend already triggered warn or exceeded.
func EvaluateUsageBudget(summary UsageSummary, maxCostUSD, warnCostUSD float64) (*BudgetEvaluation, error) {
	if err := ValidateUsageBudgetThresholds(maxCostUSD, warnCostUSD); err != nil {
		return nil, err
	}
	if maxCostUSD == 0 && warnCostUSD == 0 {
		return nil, nil
	}

	actual := roundCostUSD(summary.TotalCostUSD)
	maxRounded := roundCostUSD(maxCostUSD)
	warnRounded := roundCostUSD(warnCostUSD)

	unpricedRuns := summary.UnpricedRuns
	unpricedTokens := summary.UnpricedTokens
	if unpricedTokens == 0 && summary.TotalTokens > 0 && actual <= 0 {
		unpricedTokens = int64(summary.TotalTokens)
		if summary.TotalRuns > 0 {
			unpricedRuns = summary.TotalRuns
		} else {
			unpricedRuns = 1
		}
	}

	eval := &BudgetEvaluation{
		MaxCostUSD:     maxRounded,
		WarnCostUSD:    warnRounded,
		ActualCostUSD:  actual,
		UnpricedRuns:   unpricedRuns,
		UnpricedTokens: unpricedTokens,
		Status:         BudgetStatusOK,
	}

	if maxRounded > 0 {
		eval.PercentOfMax = math.Round((actual/maxRounded)*100*percentRoundFactor) / percentRoundFactor
		if actual > maxRounded {
			eval.Exceeded = true
			eval.Status = BudgetStatusExceeded
		}
	}

	if warnRounded > 0 && actual >= warnRounded {
		eval.Warning = true
		if !eval.Exceeded {
			eval.Status = BudgetStatusWarn
		}
	}

	if eval.Status == BudgetStatusOK && unpricedTokens > 0 {
		eval.Status = BudgetStatusUnpriced
	}

	eval.Message = formatBudgetEvaluationMessage(eval)
	return eval, nil
}

func formatBudgetEvaluationMessage(eval *BudgetEvaluation) string {
	unpricedSuffix := ""
	if eval.UnpricedTokens > 0 {
		unpricedSuffix = fmt.Sprintf(" (plus %d unpriced tokens across %d run(s))", eval.UnpricedTokens, eval.UnpricedRuns)
	}
	switch eval.Status {
	case BudgetStatusExceeded:
		return fmt.Sprintf("LLM spend $%.6f exceeded max budget $%.6f (%.1f%% of limit)%s",
			eval.ActualCostUSD, eval.MaxCostUSD, eval.PercentOfMax, unpricedSuffix)
	case BudgetStatusWarn:
		if eval.MaxCostUSD > 0 {
			return fmt.Sprintf("LLM spend $%.6f reached warning threshold $%.6f (%.1f%% of $%.6f max)%s",
				eval.ActualCostUSD, eval.WarnCostUSD, eval.PercentOfMax, eval.MaxCostUSD, unpricedSuffix)
		}
		return fmt.Sprintf("LLM spend $%.6f reached warning threshold $%.6f%s",
			eval.ActualCostUSD, eval.WarnCostUSD, unpricedSuffix)
	case BudgetStatusUnpriced:
		if eval.ActualCostUSD > 0 {
			return fmt.Sprintf("unpriced: %d tokens across %d run(s) have unknown cost (priced spend $%.6f); configure %s or use --max-tokens / --token-budget-warn",
				eval.UnpricedTokens, eval.UnpricedRuns, eval.ActualCostUSD, paths.ModelPricingConfigRel())
		}
		return fmt.Sprintf("unpriced: %d tokens across %d run(s), cost unknown; configure %s or use --max-tokens / --token-budget-warn",
			eval.UnpricedTokens, eval.UnpricedRuns, paths.ModelPricingConfigRel())
	default:
		if eval.MaxCostUSD > 0 {
			return fmt.Sprintf("LLM spend $%.6f within budget limit $%.6f (%.1f%% of limit)",
				eval.ActualCostUSD, eval.MaxCostUSD, eval.PercentOfMax)
		}
		return fmt.Sprintf("LLM spend $%.6f below warning threshold $%.6f",
			eval.ActualCostUSD, eval.WarnCostUSD)
	}
}

func roundCostUSD(v float64) float64 {
	return math.Round(v*costUSDRoundFactor) / costUSDRoundFactor
}

// UsageCSVHeader returns the ordered CSV column names written by FormatUsageCSV.
func UsageCSVHeader() []string {
	return []string{
		"timestamp",
		"execution_id",
		"session_id",
		"task_id",
		"provider",
		"model",
		"prompt_tokens",
		"completion_tokens",
		"total_tokens",
		"cost_usd",
		"status",
		"error",
	}
}

// neutralizeCSVFormulaCell mitigates CSV/spreadsheet formula injection (CWE-1236)
// per OWASP guidance by prefixing text cells that begin with formula trigger
// characters (=, +, -, @, TAB, CR) — including after leading whitespace — with a
// single quote so spreadsheet applications treat them as literal text.
func neutralizeCSVFormulaCell(val string) string {
	if val == "" {
		return val
	}
	if isCSVFormulaTrigger(val) {
		return csvFormulaEscapePrefix + val
	}
	trimmed := strings.TrimLeftFunc(val, unicode.IsSpace)
	if trimmed != "" && isCSVFormulaTrigger(trimmed) {
		return csvFormulaEscapePrefix + val
	}
	return val
}

func isCSVFormulaTrigger(s string) bool {
	if s == "" {
		return false
	}
	return strings.IndexByte(csvFormulaTriggerChars, s[0]) >= 0
}

// FormatUsageCSV writes usage records in RFC 4180 CSV format to w, always emitting
// the header row first even when records is empty. Text cells are neutralized
// against CSV formula injection (CWE-1236) while numeric columns remain numeric.
func FormatUsageCSV(w io.Writer, records []UsageRecord) error {
	if w == nil {
		return errfmt.Errorf("writer is required to format usage CSV")
	}

	cw := csv.NewWriter(w)
	if err := cw.Write(UsageCSVHeader()); err != nil {
		return errfmt.Newf("write usage CSV header").Wrap(err)
	}

	for _, rec := range records {
		totalTokens := rec.TotalTokens
		if totalTokens == 0 && (rec.PromptTokens > 0 || rec.CompletionTokens > 0) {
			totalTokens = rec.PromptTokens + rec.CompletionTokens
		}
		row := []string{
			neutralizeCSVFormulaCell(rec.Timestamp),
			neutralizeCSVFormulaCell(rec.ExecutionID),
			neutralizeCSVFormulaCell(rec.SessionID),
			neutralizeCSVFormulaCell(rec.TaskID),
			neutralizeCSVFormulaCell(rec.Provider),
			neutralizeCSVFormulaCell(rec.Model),
			strconv.Itoa(rec.PromptTokens),
			strconv.Itoa(rec.CompletionTokens),
			strconv.Itoa(totalTokens),
			strconv.FormatFloat(roundCostUSD(rec.CostUSD), 'f', 6, 64),
			neutralizeCSVFormulaCell(rec.Status),
			neutralizeCSVFormulaCell(rec.Error),
		}
		if err := cw.Write(row); err != nil {
			return errfmt.Newf("write usage CSV row").Wrap(err)
		}
	}

	cw.Flush()
	if err := cw.Error(); err != nil {
		return errfmt.Newf("flush usage CSV writer").Wrap(err)
	}
	return nil
}

// SummarizeUsageByPlan groups LLM usage records by PlanID (falling back to BLIID, a PRI-/BLI-
// prefixed TaskID, or UnassignedPlanLabel) and returns deterministically sorted rollups:
// descending CostUSD, then descending TotalTokens, then ascending PlanID.
func SummarizeUsageByPlan(records []UsageRecord) []PlanUsageRollup {
	if len(records) == 0 {
		return make([]PlanUsageRollup, 0)
	}

	grouped := make(map[string]*PlanUsageRollup)
	var grandTotalCost float64
	var grandTotalTokens int64

	for _, rec := range records {
		totalTokens := rec.TotalTokens
		if totalTokens == 0 && (rec.PromptTokens > 0 || rec.CompletionTokens > 0) {
			totalTokens = rec.PromptTokens + rec.CompletionTokens
		}
		tokens64 := int64(totalTokens)

		planKey := resolveUsagePlanKey(rec)
		bucket, exists := grouped[planKey]
		if !exists {
			bucket = &PlanUsageRollup{PlanID: planKey}
			grouped[planKey] = bucket
		}
		bucket.Calls++
		if isUsageError(rec) {
			bucket.ErrorCalls++
		}
		bucket.TotalTokens += tokens64
		if !math.IsNaN(rec.CostUSD) && !math.IsInf(rec.CostUSD, 0) {
			bucket.CostUSD += rec.CostUSD
			grandTotalCost += rec.CostUSD
		}
		grandTotalTokens += tokens64
	}

	grandTotalCost = roundCostUSD(grandTotalCost)

	rollups := make([]PlanUsageRollup, 0, len(grouped))
	for _, bucket := range grouped {
		bucket.CostUSD = roundCostUSD(bucket.CostUSD)
		switch {
		case grandTotalCost > 0:
			bucket.SharePct = math.Round((bucket.CostUSD/grandTotalCost)*100*percentRoundFactor) / percentRoundFactor
		case grandTotalTokens > 0:
			bucket.SharePct = math.Round((float64(bucket.TotalTokens)/float64(grandTotalTokens))*100*percentRoundFactor) / percentRoundFactor
		default:
			bucket.SharePct = 0
		}
		rollups = append(rollups, *bucket)
	}

	sort.Slice(rollups, func(i, j int) bool {
		if rollups[i].CostUSD != rollups[j].CostUSD {
			return rollups[i].CostUSD > rollups[j].CostUSD
		}
		if rollups[i].TotalTokens != rollups[j].TotalTokens {
			return rollups[i].TotalTokens > rollups[j].TotalTokens
		}
		return rollups[i].PlanID < rollups[j].PlanID
	})

	return rollups
}

func resolveUsagePlanKey(rec UsageRecord) string {
	if planID := strings.TrimSpace(rec.PlanID); planID != "" {
		return planID
	}
	if bliID := strings.TrimSpace(rec.BLIID); bliID != "" {
		return bliID
	}
	if taskID := strings.TrimSpace(rec.TaskID); taskID != "" {
		upper := strings.ToUpper(taskID)
		if strings.HasPrefix(upper, "PRI-") || strings.HasPrefix(upper, "BLI-") {
			if idx := strings.IndexAny(taskID, "/:"); idx > 0 {
				return strings.TrimSpace(taskID[:idx])
			}
			return taskID
		}
	}
	return UnassignedPlanLabel
}

// InferUsageWindow computes the elapsed duration between the earliest and latest valid
// timestamps in records. Returns 0 when fewer than two distinct valid timestamps exist.
func InferUsageWindow(records []UsageRecord) time.Duration {
	var earliest, latest time.Time
	for _, rec := range records {
		ts, ok := parseUsageTimestamp(rec.Timestamp)
		if !ok {
			continue
		}
		if earliest.IsZero() || ts.Before(earliest) {
			earliest = ts
		}
		if latest.IsZero() || ts.After(latest) {
			latest = ts
		}
	}
	if earliest.IsZero() || !latest.After(earliest) {
		return 0
	}
	return latest.Sub(earliest)
}

// ComputeBurnRate extrapolates daily, weekly, and 30-day spend and daily token velocity from
// summary over the given observation window. Gracefully returns zeros without NaN or Inf
// when window <= 0 or summary has no runs.
func ComputeBurnRate(summary UsageSummary, window time.Duration) BurnRateProjection {
	if window <= 0 || summary.TotalRuns <= 0 {
		return BurnRateProjection{}
	}

	windowHours := window.Hours()
	if windowHours <= 0 || math.IsNaN(windowHours) || math.IsInf(windowHours, 0) {
		return BurnRateProjection{}
	}

	scaleToDay := float64(hoursPerDay) / windowHours
	if math.IsNaN(scaleToDay) || math.IsInf(scaleToDay, 0) {
		return BurnRateProjection{}
	}

	totalCost := summary.TotalCostUSD
	if math.IsNaN(totalCost) || math.IsInf(totalCost, 0) || totalCost < 0 {
		totalCost = 0
	}

	dailyCostRaw := totalCost * scaleToDay
	weeklyCostRaw := dailyCostRaw * daysPerWeek
	monthlyCostRaw := dailyCostRaw * daysPerMonth

	proj := BurnRateProjection{
		WindowHours: math.Round(windowHours*percentRoundFactor) / percentRoundFactor,
	}
	if !math.IsNaN(dailyCostRaw) && !math.IsInf(dailyCostRaw, 0) {
		proj.DailyCostUSD = roundCostUSD(dailyCostRaw)
	}
	if !math.IsNaN(weeklyCostRaw) && !math.IsInf(weeklyCostRaw, 0) {
		proj.WeeklyCostUSD = roundCostUSD(weeklyCostRaw)
	}
	if !math.IsNaN(monthlyCostRaw) && !math.IsInf(monthlyCostRaw, 0) {
		proj.MonthlyCostUSD = roundCostUSD(monthlyCostRaw)
	}

	if summary.TotalTokens > 0 {
		dailyTokensFloat := math.Round(float64(summary.TotalTokens) * scaleToDay)
		if !math.IsNaN(dailyTokensFloat) && !math.IsInf(dailyTokensFloat, 0) && dailyTokensFloat > 0 {
			if dailyTokensFloat >= float64(math.MaxInt64) {
				proj.DailyTokens = math.MaxInt64
			} else {
				proj.DailyTokens = int64(dailyTokensFloat)
			}
		}
	}

	return proj
}

func populateUsageRollups(summary *UsageSummary, records []UsageRecord) {
	if summary == nil || len(records) == 0 {
		return
	}

	dayMap := make(map[string]*PeriodUsageRollup)
	monthMap := make(map[string]*PeriodUsageRollup)
	scopeMap := make(map[string]*DimensionUsageRollup)
	personaMap := make(map[string]*DimensionUsageRollup)

	ptd := &ProjectToDateRollup{}

	for _, rec := range records {
		totalTokens := int64(recordTotalTokens(rec))
		prompt := int64(rec.PromptTokens)
		comp := int64(rec.CompletionTokens)
		cacheCreate := int64(rec.CacheCreationTokens)
		cacheRead := int64(rec.CacheReadTokens)
		cost := rec.CostUSD
		if math.IsNaN(cost) || math.IsInf(cost, 0) {
			cost = 0
		}

		ptd.Runs++
		ptd.PromptTokens += prompt
		ptd.CompletionTokens += comp
		ptd.CacheCreationTokens += cacheCreate
		ptd.CacheReadTokens += cacheRead
		ptd.TotalTokens += totalTokens
		ptd.CostUSD += cost

		if day := resolveUsageDay(rec); day != "" {
			if ptd.FirstDay == "" || day < ptd.FirstDay {
				ptd.FirstDay = day
			}
			if ptd.LastDay == "" || day > ptd.LastDay {
				ptd.LastDay = day
			}
			accumulatePeriodRollup(dayMap, day, prompt, comp, cacheCreate, cacheRead, totalTokens, cost)
			if len(day) >= 7 {
				month := day[:7]
				accumulatePeriodRollup(monthMap, month, prompt, comp, cacheCreate, cacheRead, totalTokens, cost)
			}
		}

		scope := resolveUsageScope(rec)
		accumulateDimensionRollup(scopeMap, scope, prompt, comp, cacheCreate, cacheRead, totalTokens, cost)

		persona := resolveUsagePersonaLabel(rec)
		accumulateDimensionRollup(personaMap, persona, prompt, comp, cacheCreate, cacheRead, totalTokens, cost)
	}

	ptd.Days = len(dayMap)
	ptd.CostUSD = roundCostUSD(ptd.CostUSD)
	summary.ProjectToDate = ptd
	summary.ModelRouting = SummarizeModelRouting(records)
	summary.ByDay = finalizePeriodRollups(dayMap)
	summary.ByMonth = finalizePeriodRollups(monthMap)
	summary.ByScope = finalizeDimensionRollups(scopeMap)
	summary.ByPersona = finalizeDimensionRollups(personaMap)
	summary.ByModelTier = SummarizeUsageByModelTier(records)
}

func accumulateUsageBucket(runs *int, prompt, comp, cacheCreate, cacheRead, total *int64, cost *float64, dPrompt, dComp, dCacheCreate, dCacheRead, dTotal int64, dCost float64) {
	*runs++
	*prompt += dPrompt
	*comp += dComp
	*cacheCreate += dCacheCreate
	*cacheRead += dCacheRead
	*total += dTotal
	*cost += dCost
}

func accumulatePeriodRollup(m map[string]*PeriodUsageRollup, period string, prompt, comp, cacheCreate, cacheRead, total int64, cost float64) {
	bucket, ok := m[period]
	if !ok {
		bucket = &PeriodUsageRollup{Period: period}
		m[period] = bucket
	}
	accumulateUsageBucket(&bucket.Runs, &bucket.PromptTokens, &bucket.CompletionTokens, &bucket.CacheCreationTokens, &bucket.CacheReadTokens, &bucket.TotalTokens, &bucket.CostUSD, prompt, comp, cacheCreate, cacheRead, total, cost)
}

func accumulateDimensionRollup(m map[string]*DimensionUsageRollup, key string, prompt, comp, cacheCreate, cacheRead, total int64, cost float64) {
	bucket, ok := m[key]
	if !ok {
		bucket = &DimensionUsageRollup{Key: key}
		m[key] = bucket
	}
	accumulateUsageBucket(&bucket.Runs, &bucket.PromptTokens, &bucket.CompletionTokens, &bucket.CacheCreationTokens, &bucket.CacheReadTokens, &bucket.TotalTokens, &bucket.CostUSD, prompt, comp, cacheCreate, cacheRead, total, cost)
}

func finalizePeriodRollups(m map[string]*PeriodUsageRollup) []PeriodUsageRollup {
	out := make([]PeriodUsageRollup, 0, len(m))
	for _, b := range m {
		b.CostUSD = roundCostUSD(b.CostUSD)
		out = append(out, *b)
	}
	// Most recent period first for operator readability.
	sort.Slice(out, func(i, j int) bool {
		return out[i].Period > out[j].Period
	})
	return out
}

func finalizeDimensionRollups(m map[string]*DimensionUsageRollup) []DimensionUsageRollup {
	out := make([]DimensionUsageRollup, 0, len(m))
	for _, b := range m {
		b.CostUSD = roundCostUSD(b.CostUSD)
		out = append(out, *b)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].TotalTokens != out[j].TotalTokens {
			return out[i].TotalTokens > out[j].TotalTokens
		}
		return out[i].Key < out[j].Key
	})
	return out
}

// ValidateUsageTokenBudgetThresholds rejects negative token budget thresholds fail-closed.
func ValidateUsageTokenBudgetThresholds(maxTokens, warnTokens int64) error {
	if maxTokens < 0 {
		return errfmt.Errorf("max-tokens must be >= 0, got %d", maxTokens)
	}
	if warnTokens < 0 {
		return errfmt.Errorf("token-budget-warn must be >= 0, got %d", warnTokens)
	}
	return nil
}

// EvaluateUsageTokenBudget evaluates summary.TotalTokens against optional max and warning token thresholds.
// Returns nil, nil when both thresholds are 0 (disabled).
func EvaluateUsageTokenBudget(summary UsageSummary, maxTokens, warnTokens int64) (*TokenBudgetEvaluation, error) {
	if err := ValidateUsageTokenBudgetThresholds(maxTokens, warnTokens); err != nil {
		return nil, err
	}
	if maxTokens == 0 && warnTokens == 0 {
		return nil, nil
	}

	actual := int64(summary.TotalTokens)
	eval := &TokenBudgetEvaluation{
		MaxTokens:    maxTokens,
		WarnTokens:   warnTokens,
		ActualTokens: actual,
		Status:       BudgetStatusOK,
	}

	if maxTokens > 0 {
		eval.PercentOfMax = math.Round((float64(actual)/float64(maxTokens))*100*percentRoundFactor) / percentRoundFactor
		if actual > maxTokens {
			eval.Exceeded = true
			eval.Status = BudgetStatusExceeded
		}
	}

	if warnTokens > 0 && actual >= warnTokens {
		eval.Warning = true
		if !eval.Exceeded {
			eval.Status = BudgetStatusWarn
		}
	}

	eval.Message = formatTokenBudgetEvaluationMessage(eval)
	return eval, nil
}

func formatTokenBudgetEvaluationMessage(eval *TokenBudgetEvaluation) string {
	switch eval.Status {
	case BudgetStatusExceeded:
		return fmt.Sprintf("LLM tokens %d exceeded max token budget %d (%.1f%% of limit)",
			eval.ActualTokens, eval.MaxTokens, eval.PercentOfMax)
	case BudgetStatusWarn:
		if eval.MaxTokens > 0 {
			return fmt.Sprintf("LLM tokens %d reached warning threshold %d (%.1f%% of %d max)",
				eval.ActualTokens, eval.WarnTokens, eval.PercentOfMax, eval.MaxTokens)
		}
		return fmt.Sprintf("LLM tokens %d reached warning threshold %d",
			eval.ActualTokens, eval.WarnTokens)
	default:
		if eval.MaxTokens > 0 {
			return fmt.Sprintf("LLM tokens %d within token budget limit %d (%.1f%% of limit)",
				eval.ActualTokens, eval.MaxTokens, eval.PercentOfMax)
		}
		return fmt.Sprintf("LLM tokens %d below warning threshold %d",
			eval.ActualTokens, eval.WarnTokens)
	}
}

func normalizeUsageModelTier(raw string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case UsageModelTierHeavy, "tier_1_complex":
		return UsageModelTierHeavy, true
	case UsageModelTierStandard, "tier_2_simple", "tier_1_routine":
		return UsageModelTierStandard, true
	case UsageModelTierFast, "tier_3_light", "tier_3_simple":
		return UsageModelTierFast, true
	default:
		return "", false
	}
}

func extractTierFromResolvedModelRouting(raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", false
	}
	m := reResolvedModelRoutingTier.FindStringSubmatch(trimmed)
	if len(m) < 2 {
		return "", false
	}
	return normalizeUsageModelTier(m[1])
}

func resolveUsageModelTier(rec UsageRecord) string {
	if tier, ok := normalizeUsageModelTier(rec.ModelTier); ok {
		return tier
	}
	if tier, ok := extractTierFromResolvedModelRouting(rec.ResolvedModelRouting); ok {
		return tier
	}
	return UsageModelTierUnspecified
}

func hasResolvedModelRouting(rec UsageRecord) bool {
	return strings.TrimSpace(rec.ResolvedModelRouting) != ""
}

func modelTierSortRank(tier string) int {
	switch tier {
	case UsageModelTierHeavy:
		return 0
	case UsageModelTierStandard:
		return 1
	case UsageModelTierFast:
		return 2
	case UsageModelTierUnspecified:
		return 3
	default:
		return 4
	}
}

func roundPercent(v float64) float64 {
	return math.Round(v*percentRoundFactor) / percentRoundFactor
}

func roundLatencyMS(v float64) float64 {
	return math.Round(v*latencyMSRoundFactor) / latencyMSRoundFactor
}

// computePercentileMS computes the nearest-rank percentile p (in (0, 100]) over a sorted slice of positive latency values in ms.
func computePercentileMS(sorted []float64, p float64) float64 {
	n := len(sorted)
	if n == 0 || p <= 0 {
		return 0
	}
	idx := int(math.Ceil((p/100.0)*float64(n))) - 1
	if idx < 0 {
		idx = 0
	}
	if idx >= n {
		idx = n - 1
	}
	return roundLatencyMS(sorted[idx])
}

// SummarizeModelRouting computes overall resolved_model_routing hit rate and p50/p95 latency
// across all records. Returns nil when records is empty.
func SummarizeModelRouting(records []UsageRecord) *ModelRoutingSummary {
	if len(records) == 0 {
		return nil
	}
	summary := &ModelRoutingSummary{
		TotalRuns: len(records),
	}
	latencies := make([]float64, 0, len(records))
	for _, rec := range records {
		if hasResolvedModelRouting(rec) {
			summary.ResolvedRoutingCount++
		}
		if !math.IsNaN(rec.LatencyMS) && !math.IsInf(rec.LatencyMS, 0) && rec.LatencyMS > 0 {
			latencies = append(latencies, rec.LatencyMS)
		}
	}
	summary.RoutingHitRatePct = roundPercent((float64(summary.ResolvedRoutingCount) / float64(summary.TotalRuns)) * 100)
	if len(latencies) > 0 {
		sort.Float64s(latencies)
		summary.LatencySamples = len(latencies)
		summary.P50LatencyMS = computePercentileMS(latencies, 50)
		summary.P95LatencyMS = computePercentileMS(latencies, 95)
	}
	return summary
}

// SummarizeUsageByModelTier aggregates resolved_model_routing hit rates, p50/p95 latency ms,
// token counts, and USD cost breakdowns per canonical model_tier (heavy, standard, fast, unspecified),
// ordered deterministically in canonical tier order.
func SummarizeUsageByModelTier(records []UsageRecord) []ModelTierUsageRollup {
	if len(records) == 0 {
		return make([]ModelTierUsageRollup, 0)
	}

	type tierAccumulator struct {
		rollup    ModelTierUsageRollup
		latencies []float64
	}

	grouped := make(map[string]*tierAccumulator)
	var grandTotalCost float64
	var grandTotalTokens int64

	for _, rec := range records {
		tier := resolveUsageModelTier(rec)
		acc, exists := grouped[tier]
		if !exists {
			acc = &tierAccumulator{
				rollup: ModelTierUsageRollup{ModelTier: tier},
			}
			grouped[tier] = acc
		}

		totalTokens := int64(recordTotalTokens(rec))
		cost := rec.CostUSD
		if math.IsNaN(cost) || math.IsInf(cost, 0) {
			cost = 0
		}

		acc.rollup.Runs++
		if isUsageSuccess(rec) {
			acc.rollup.SuccessRuns++
		}
		if isUsageError(rec) {
			acc.rollup.ErrorRuns++
		}
		if hasResolvedModelRouting(rec) {
			acc.rollup.ResolvedRoutingCount++
		}
		if !math.IsNaN(rec.LatencyMS) && !math.IsInf(rec.LatencyMS, 0) && rec.LatencyMS > 0 {
			acc.latencies = append(acc.latencies, rec.LatencyMS)
		}
		acc.rollup.PromptTokens += int64(rec.PromptTokens)
		acc.rollup.CompletionTokens += int64(rec.CompletionTokens)
		acc.rollup.CacheCreationTokens += int64(rec.CacheCreationTokens)
		acc.rollup.CacheReadTokens += int64(rec.CacheReadTokens)
		acc.rollup.TotalTokens += totalTokens
		acc.rollup.CostUSD += cost

		grandTotalCost += cost
		grandTotalTokens += totalTokens
	}

	grandTotalCost = roundCostUSD(grandTotalCost)

	out := make([]ModelTierUsageRollup, 0, len(grouped))
	for _, acc := range grouped {
		r := acc.rollup
		r.CostUSD = roundCostUSD(r.CostUSD)
		if r.Runs > 0 {
			r.RoutingHitRatePct = roundPercent((float64(r.ResolvedRoutingCount) / float64(r.Runs)) * 100)
		}
		if len(acc.latencies) > 0 {
			sort.Float64s(acc.latencies)
			r.LatencySamples = len(acc.latencies)
			r.P50LatencyMS = computePercentileMS(acc.latencies, 50)
			r.P95LatencyMS = computePercentileMS(acc.latencies, 95)
		}
		switch {
		case grandTotalCost > 0:
			r.SharePct = roundPercent((r.CostUSD / grandTotalCost) * 100)
		case grandTotalTokens > 0:
			r.SharePct = roundPercent((float64(r.TotalTokens) / float64(grandTotalTokens)) * 100)
		default:
			r.SharePct = 0
		}
		out = append(out, r)
	}

	sort.Slice(out, func(i, j int) bool {
		ri, rj := modelTierSortRank(out[i].ModelTier), modelTierSortRank(out[j].ModelTier)
		if ri != rj {
			return ri < rj
		}
		return out[i].ModelTier < out[j].ModelTier
	})

	return out
}
