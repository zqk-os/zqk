package swarm

import (
	"errors"
	"math"
	"os"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const tokensPerMillion = 1_000_000.0

// ModelPricingRate specifies per-1M-token USD pricing rates for a model.
type ModelPricingRate struct {
	InputPerMillion      float64 `json:"input_per_million" yaml:"input_per_million"`
	OutputPerMillion     float64 `json:"output_per_million" yaml:"output_per_million"`
	CacheWritePerMillion float64 `json:"cache_write_per_million,omitempty" yaml:"cache_write_per_million,omitempty"`
	CacheReadPerMillion  float64 `json:"cache_read_per_million,omitempty" yaml:"cache_read_per_million,omitempty"`
}

// ModelPricingConfig represents the workspace pricing configuration file (.zqk/config/model_pricing.yaml).
type ModelPricingConfig struct {
	DisableBuiltinDefaults bool                        `json:"disable_builtin_defaults,omitempty" yaml:"disable_builtin_defaults,omitempty"`
	Models                 map[string]ModelPricingRate `json:"models" yaml:"models"`
}

// ModelPricingTable resolves per-model token rates using workspace overrides
// and (unless disabled) built-in default rates for well-known models.
type ModelPricingTable struct {
	workspace map[string]ModelPricingRate
	builtins  map[string]ModelPricingRate
}

// DefaultModelPricingRates returns a copy of the built-in per-1M-token USD rates
// for well-known Claude, OpenAI, and Gemini models.
func DefaultModelPricingRates() map[string]ModelPricingRate {
	return map[string]ModelPricingRate{
		// Anthropic Claude models
		"claude-opus-4-6":   {InputPerMillion: 5.00, OutputPerMillion: 25.00, CacheWritePerMillion: 6.25, CacheReadPerMillion: 0.50},
		"claude-opus-4-5":   {InputPerMillion: 5.00, OutputPerMillion: 25.00, CacheWritePerMillion: 6.25, CacheReadPerMillion: 0.50},
		"claude-opus-4-1":   {InputPerMillion: 15.00, OutputPerMillion: 75.00, CacheWritePerMillion: 18.75, CacheReadPerMillion: 1.50},
		"claude-opus-4":     {InputPerMillion: 15.00, OutputPerMillion: 75.00, CacheWritePerMillion: 18.75, CacheReadPerMillion: 1.50},
		"claude-sonnet-4-6": {InputPerMillion: 3.00, OutputPerMillion: 15.00, CacheWritePerMillion: 3.75, CacheReadPerMillion: 0.30},
		"claude-sonnet-4-5": {InputPerMillion: 3.00, OutputPerMillion: 15.00, CacheWritePerMillion: 3.75, CacheReadPerMillion: 0.30},
		"claude-sonnet-4":   {InputPerMillion: 3.00, OutputPerMillion: 15.00, CacheWritePerMillion: 3.75, CacheReadPerMillion: 0.30},
		"claude-haiku-4-5":  {InputPerMillion: 1.00, OutputPerMillion: 5.00, CacheWritePerMillion: 1.25, CacheReadPerMillion: 0.10},
		"claude-3-7-sonnet": {InputPerMillion: 3.00, OutputPerMillion: 15.00, CacheWritePerMillion: 3.75, CacheReadPerMillion: 0.30},
		"claude-3-5-sonnet": {InputPerMillion: 3.00, OutputPerMillion: 15.00, CacheWritePerMillion: 3.75, CacheReadPerMillion: 0.30},
		"claude-3-5-haiku":  {InputPerMillion: 0.80, OutputPerMillion: 4.00, CacheWritePerMillion: 1.00, CacheReadPerMillion: 0.08},
		"claude-3-opus":     {InputPerMillion: 15.00, OutputPerMillion: 75.00, CacheWritePerMillion: 18.75, CacheReadPerMillion: 1.50},
		"claude-3-haiku":    {InputPerMillion: 0.25, OutputPerMillion: 1.25, CacheWritePerMillion: 0.30, CacheReadPerMillion: 0.03},

		// OpenAI models
		"gpt-4.1-nano": {InputPerMillion: 0.10, OutputPerMillion: 0.40, CacheReadPerMillion: 0.025},
		"gpt-4.1-mini": {InputPerMillion: 0.40, OutputPerMillion: 1.60, CacheReadPerMillion: 0.10},
		"gpt-4.1":      {InputPerMillion: 2.00, OutputPerMillion: 8.00, CacheReadPerMillion: 0.50},
		"gpt-4o-mini":  {InputPerMillion: 0.15, OutputPerMillion: 0.60, CacheReadPerMillion: 0.075},
		"gpt-4o":       {InputPerMillion: 2.50, OutputPerMillion: 10.00, CacheReadPerMillion: 1.25},
		"o4-mini":      {InputPerMillion: 1.10, OutputPerMillion: 4.40, CacheReadPerMillion: 0.275},
		"o3-mini":      {InputPerMillion: 1.10, OutputPerMillion: 4.40, CacheReadPerMillion: 0.55},
		"o3":           {InputPerMillion: 2.00, OutputPerMillion: 8.00, CacheReadPerMillion: 0.50},

		// Google Gemini models
		"gemini-2.5-pro":   {InputPerMillion: 1.25, OutputPerMillion: 10.00, CacheReadPerMillion: 0.3125},
		"gemini-2.5-flash": {InputPerMillion: 0.30, OutputPerMillion: 2.50, CacheReadPerMillion: 0.075},
		"gemini-2.0-flash": {InputPerMillion: 0.10, OutputPerMillion: 0.40, CacheReadPerMillion: 0.025},
	}
}

// ValidateModelPricingRate rejects negative, NaN, or infinite rate values fail-closed.
func ValidateModelPricingRate(model string, rate ModelPricingRate) error {
	if err := validateRateField(model, "input_per_million", rate.InputPerMillion); err != nil {
		return err
	}
	if err := validateRateField(model, "output_per_million", rate.OutputPerMillion); err != nil {
		return err
	}
	if err := validateRateField(model, "cache_write_per_million", rate.CacheWritePerMillion); err != nil {
		return err
	}
	if err := validateRateField(model, "cache_read_per_million", rate.CacheReadPerMillion); err != nil {
		return err
	}
	return nil
}

func validateRateField(model, field string, val float64) error {
	if math.IsNaN(val) || math.IsInf(val, 0) || val < 0 {
		return errfmt.Errorf("model pricing %q.%s must be a finite number >= 0, got %v", model, field, val)
	}
	return nil
}

// LoadModelPricingTable loads workspace model pricing overrides from
// <projectRoot>/.zqk/config/model_pricing.yaml and merges them over built-in defaults
// (unless disable_builtin_defaults is set). A missing config file is valid and returns
// the built-in default pricing table.
func LoadModelPricingTable(projectRoot string) (*ModelPricingTable, error) {
	table := &ModelPricingTable{
		builtins: DefaultModelPricingRates(),
	}

	root := strings.TrimSpace(projectRoot)
	if root == "" {
		return table, nil
	}

	cfgPath := paths.ModelPricingConfigPath(root)
	raw, err := fileutil.ReadFile(cfgPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return table, nil
		}
		return nil, errfmt.Newf("read model pricing config %q", cfgPath).Wrap(err)
	}

	var cfg ModelPricingConfig
	if err := yaml.Unmarshal(raw, &cfg); err != nil {
		return nil, errfmt.Newf("parse model pricing config %q", cfgPath).Wrap(err)
	}

	if cfg.DisableBuiltinDefaults {
		table.builtins = nil
	}

	if len(cfg.Models) > 0 {
		workspace := make(map[string]ModelPricingRate, len(cfg.Models))
		for rawModel, rate := range cfg.Models {
			norm := strings.ToLower(strings.TrimSpace(rawModel))
			if norm == "" {
				return nil, errfmt.Errorf("model pricing config %q contains an empty model key", cfgPath)
			}
			if err := ValidateModelPricingRate(norm, rate); err != nil {
				return nil, err
			}
			workspace[norm] = rate
		}
		table.workspace = workspace
	}

	return table, nil
}

// Lookup resolves pricing rates for model using exact match first, then longest
// boundary-aware prefix match. Workspace overrides always take precedence over
// built-in defaults.
func (t *ModelPricingTable) Lookup(model string) (ModelPricingRate, bool) {
	if t == nil {
		return ModelPricingRate{}, false
	}
	norm := strings.ToLower(strings.TrimSpace(model))
	if norm == "" {
		return ModelPricingRate{}, false
	}

	candidates := []string{norm}
	if idx := strings.LastIndex(norm, "/"); idx >= 0 && idx+1 < len(norm) {
		candidates = append(candidates, norm[idx+1:])
	}

	for _, cand := range candidates {
		if rate, ok := lookupModelRateInMap(t.workspace, cand); ok {
			return rate, true
		}
	}
	for _, cand := range candidates {
		if rate, ok := lookupModelRateInMap(t.builtins, cand); ok {
			return rate, true
		}
	}
	return ModelPricingRate{}, false
}

func lookupModelRateInMap(rates map[string]ModelPricingRate, model string) (ModelPricingRate, bool) {
	if len(rates) == 0 {
		return ModelPricingRate{}, false
	}
	if rate, ok := rates[model]; ok {
		return rate, true
	}
	bestLen := 0
	var bestRate ModelPricingRate
	found := false
	for prefix, rate := range rates {
		if len(prefix) <= bestLen {
			continue
		}
		if matchesModelPrefix(model, prefix) {
			bestLen = len(prefix)
			bestRate = rate
			found = true
		}
	}
	return bestRate, found
}

func matchesModelPrefix(model, prefix string) bool {
	if !strings.HasPrefix(model, prefix) {
		return false
	}
	if len(model) == len(prefix) {
		return true
	}
	switch model[len(prefix)] {
	case '-', '.', ':', '@', '/':
		return true
	default:
		return false
	}
}

// ComputeUsageRecordCost calculates the USD cost of rec given per-1M-token rates.
func ComputeUsageRecordCost(rec UsageRecord, rate ModelPricingRate) float64 {
	prompt := max(0, rec.PromptTokens)
	completion := max(0, rec.CompletionTokens)
	cacheCreate := max(0, rec.CacheCreationTokens)
	cacheRead := max(0, rec.CacheReadTokens)

	cost := (float64(prompt)*rate.InputPerMillion +
		float64(completion)*rate.OutputPerMillion +
		float64(cacheCreate)*rate.CacheWritePerMillion +
		float64(cacheRead)*rate.CacheReadPerMillion) / tokensPerMillion
	if math.IsNaN(cost) || math.IsInf(cost, 0) || cost < 0 {
		return 0
	}
	return roundCostUSD(cost)
}

// PriceRecord populates rec.CostUSD if the record currently has no price (CostUSD <= 0),
// has positive token usage, and matches a rate in the pricing table.
// Returns true if the record has a positive price after evaluation (already priced or newly priced).
func (t *ModelPricingTable) PriceRecord(rec *UsageRecord) bool {
	if rec == nil {
		return false
	}
	if !math.IsNaN(rec.CostUSD) && !math.IsInf(rec.CostUSD, 0) && rec.CostUSD > 0 {
		return true
	}
	if recordTotalTokens(*rec) <= 0 {
		return false
	}
	rate, ok := t.Lookup(rec.Model)
	if !ok {
		return false
	}
	rec.CostUSD = ComputeUsageRecordCost(*rec, rate)
	return rec.CostUSD > 0
}

// ApplyPricingToUsageRecords loads the workspace pricing table and returns a slice
// where any unpriced records (CostUSD <= 0 with positive tokens) matching configured
// or default rates have CostUSD populated.
func ApplyPricingToUsageRecords(projectRoot string, records []UsageRecord) ([]UsageRecord, error) {
	table, err := LoadModelPricingTable(projectRoot)
	if err != nil {
		return nil, err
	}
	if len(records) == 0 {
		return records, nil
	}
	out := make([]UsageRecord, len(records))
	copy(out, records)
	for i := range out {
		table.PriceRecord(&out[i])
	}
	return out, nil
}
