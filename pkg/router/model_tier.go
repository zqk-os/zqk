package router

import (
	"strings"
	"sync"
)

// Valid reports whether the ModelTier is one of the recognized tiers.
func (t ModelTier) Valid() bool {
	switch t {
	case TierFast, TierStandard, TierHeavy, TierLocal, TierInherit:
		return true
	default:
		return false
	}
}

// ParseModelTier parses a raw tier string into a canonical ModelTier.
// Returns ("", false) when the input is not a recognized tier.
func ParseModelTier(raw string) (ModelTier, bool) {
	t := ModelTier(strings.ToLower(strings.TrimSpace(raw)))
	if t.Valid() {
		return t, true
	}
	return "", false
}

// String returns the string representation of the model tier.
func (t ModelTier) String() string {
	return string(t)
}

var (
	tierClassifierMu sync.RWMutex
	customTierMap    = make(map[string]ModelTier)
)

// RegisterModelTier maps an exact model identifier to a specific tier.
func RegisterModelTier(model string, tier ModelTier) {
	tierClassifierMu.Lock()
	defer tierClassifierMu.Unlock()
	customTierMap[strings.ToLower(strings.TrimSpace(model))] = tier
}

// ClearModelTierOverrides removes all registered tier overrides (useful in testing).
func ClearModelTierOverrides() {
	tierClassifierMu.Lock()
	defer tierClassifierMu.Unlock()
	customTierMap = make(map[string]ModelTier)
}

// FastModelSubstrings are substrings that indicate a fast/low-latency model tier.
var FastModelSubstrings = []string{
	"flash", "haiku", "small", "turbo", "fast", "3.5-turbo",
}

// HeavyModelSubstrings are substrings that indicate a deep-reasoning or heavy tier.
var HeavyModelSubstrings = []string{
	"o1", "o3", "opus", "reasoning", "thinking", "r1", "qwq",
}

// LocalModelSubstrings are substrings that indicate a local/air-gapped tier.
var LocalModelSubstrings = []string{
	"ollama", "local", "llama", "deepseek-local", "qwen-local", "mistral-local", "phi",
}

// ClassifyModelTier determines the ModelTier for a model name using explicit overrides,
// known keyword heuristics, or falls back to TierStandard.
func ClassifyModelTier(model string) ModelTier {
	trimmed := strings.ToLower(strings.TrimSpace(model))
	if trimmed == "" {
		return TierStandard
	}
	if trimmed == string(TierInherit) {
		return TierInherit
	}

	tierClassifierMu.RLock()
	if tier, found := customTierMap[trimmed]; found {
		tierClassifierMu.RUnlock()
		return tier
	}
	tierClassifierMu.RUnlock()

	// Direct local prefixes
	if strings.HasPrefix(trimmed, "ollama/") || strings.HasPrefix(trimmed, "local/") {
		return TierLocal
	}

	// Fast indicators with priority (e.g. hosted turbo variants of open models)
	if strings.Contains(trimmed, "turbo") || strings.Contains(trimmed, "flash") || strings.Contains(trimmed, "haiku") {
		return TierFast
	}

	// Reasoning / Heavy models
	for _, sub := range HeavyModelSubstrings {
		if strings.Contains(trimmed, sub) {
			return TierHeavy
		}
	}

	// Local model families
	for _, sub := range LocalModelSubstrings {
		if strings.Contains(trimmed, sub) {
			return TierLocal
		}
	}

	// Fast models (mini / small / fast), taking care not to misclassify "gemini"
	if isFastSubstring(trimmed) {
		return TierFast
	}

	return TierStandard
}

func isFastSubstring(s string) bool {
	if strings.Contains(s, "4o-mini") || strings.Contains(s, "mini") && !strings.Contains(s, "gemini") {
		return true
	}
	for _, sub := range FastModelSubstrings {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}

var (
	localPersonaIndicators = []string{
		"local", "airgap", "air-gap", "air_gap", "offline",
	}
	heavyPersonaIndicators = []string{
		"architect", "tpm", "program-manager", "program_manager", "program manager",
		"security", "principal", "staff", "strategy", "planner",
	}
	fastPersonaIndicators = []string{
		"scout", "qa", "triage", "auditor", "audit", "reviewer",
		"read-only", "read_only", "readonly", "research", "observer", "docs",
	}
	standardPersonaIndicators = []string{
		"engineer", "craftsman", "developer", "implementer", "coder",
		"builder", "backend", "frontend", "fullstack", "swe",
	}
)

// ResolveTier deterministically maps a vendor-neutral persona reference (or role/title hint)
// and optional task complexity into a canonical ModelTier.
//
// Precedence:
//  1. Explicit complexity level (e.g., local/offline -> TierLocal; high/complex/heavy -> TierHeavy;
//     low/trivial/simple/fast -> TierFast; medium/normal/standard -> TierStandard; inherit -> TierInherit).
//  2. Persona role/identity indicators (local -> TierLocal; architect/tpm/security -> TierHeavy;
//     scout/qa/triage/read-only -> TierFast; engineer/craftsman/developer -> TierStandard).
//  3. Fallback -> TierInherit.
func ResolveTier(personaRef, complexity string) ModelTier {
	if tier, ok := resolveComplexityTier(complexity); ok {
		return tier
	}

	normPersona := strings.ToLower(strings.TrimSpace(personaRef))
	if normPersona == "" {
		return TierInherit
	}

	if containsAny(normPersona, localPersonaIndicators) {
		return TierLocal
	}
	if containsAny(normPersona, heavyPersonaIndicators) {
		return TierHeavy
	}
	if containsAny(normPersona, fastPersonaIndicators) {
		return TierFast
	}
	if containsAny(normPersona, standardPersonaIndicators) {
		return TierStandard
	}
	return TierInherit
}

func resolveComplexityTier(complexity string) (ModelTier, bool) {
	switch strings.ToLower(strings.TrimSpace(complexity)) {
	case "":
		return "", false
	case "local", "offline", "airgapped", "air-gapped", "air_gapped":
		return TierLocal, true
	case "high", "complex", "critical", "deep", "heavy", "xl", "large":
		return TierHeavy, true
	case "low", "trivial", "simple", "fast", "xs", "small":
		return TierFast, true
	case "medium", "moderate", "normal", "standard", "m":
		return TierStandard, true
	case "inherit":
		return TierInherit, true
	default:
		return "", false
	}
}

func containsAny(haystack string, needles []string) bool {
	for _, needle := range needles {
		if strings.Contains(haystack, needle) {
			return true
		}
	}
	return false
}
