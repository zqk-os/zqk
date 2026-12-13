package router

import (
	"strings"
	"sync"
	"unicode"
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

// ParseModelTierCompat parses a canonical ModelTier, falling back to legacy tier
// identifiers (tier_1_complex, tier_2_simple, tier_3_light, etc.) for read-time
// compatibility with pre-existing persisted objects. Write/mutation paths must
// validate strictly against ParseModelTier / CanonicalModelTiers.
func ParseModelTierCompat(raw string) (ModelTier, bool) {
	if t, ok := ParseModelTier(raw); ok {
		return t, true
	}
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "tier_1_complex":
		return TierHeavy, true
	case "tier_2_simple", "tier_1_routine":
		return TierStandard, true
	case "tier_3_light", "tier_3_simple":
		return TierFast, true
	default:
		return "", false
	}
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

// ResolveComplexityTier maps a complexity label (e.g. "high", "low", "medium")
// to its canonical ModelTier. Returns ("", false) when empty or unrecognized.
func ResolveComplexityTier(complexity string) (ModelTier, bool) {
	return resolveComplexityTier(complexity)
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

const (
	// ComplexityHigh is the canonical complexity label that routes to TierHeavy.
	ComplexityHigh = "high"
	// ComplexityLow is the canonical complexity label that routes to TierFast.
	ComplexityLow = "low"

	longSpecCharThreshold      = 300
	longSpecSentenceThreshold  = 3
	shortTrivialCharUpperBound = 120
)

var (
	// highComplexitySignals are word-boundary-matched phrases indicating architectural,
	// distributed, concurrency, security, or cross-cutting complexity that warrants TierHeavy.
	highComplexitySignals = []string{
		"redesign",
		"re design",
		"rearchitect",
		"re architect",
		"architecture",
		"architectural",
		"concurrency",
		"concurrent",
		"multi writer",
		"multiwriter",
		"distributed",
		"consensus",
		"replication",
		"sharding",
		"partitioning",
		"crash injection",
		"fault injection",
		"chaos testing",
		"data loss",
		"durability",
		"prove",
		"formal proof",
		"proof of",
		"security audit",
		"threat model",
		"cryptographic",
		"cryptography",
		"zero trust",
		"privilege escalation",
		"vulnerability",
		"migration",
		"storage layer",
		"storage engine",
		"write ahead log",
		"deadlock",
		"race condition",
		"data race",
		"memory leak",
		"lock free",
		"cross package",
		"across multiple packages",
		"multiple packages",
		"system wide",
		"state machine",
		"compaction",
		"isolation level",
	}

	// strongTrivialSignals are unambiguous word-boundary-matched phrases indicating
	// low-complexity maintenance work that routes down to TierFast when no
	// high-complexity signals are present.
	strongTrivialSignals = []string{
		"typo",
		"typos",
		"misspelling",
		"spelling",
		"docstring",
		"docstrings",
		"godoc",
		"javadoc",
		"changelog",
		"release notes",
		"gofmt",
		"prettier",
		"whitespace",
		"indentation",
		"nitpick",
		"trivial",
		"doc fix",
		"docs fix",
		"documentation fix",
		"documentation typo",
		"fix doc",
		"fix docs",
		"update doc",
		"update docs",
		"readme comment",
		"readme tweak",
		"readme typo",
		"readme fix",
		"update readme",
		"fix readme",
		"edit readme",
		"in readme",
		"in a readme",
		"code comment",
		"comment typo",
		"fix comment",
		"update comment",
		"add comment",
		"remove comment",
		"lint fix",
		"fix lint",
		"small lint",
		"linter warning",
		"unused import",
		"dead import",
		"bump version",
		"version bump",
		"formatting fix",
		"fix formatting",
		"format code",
		"rename variable",
		"rename field",
		"rename function",
		"rename file",
		"simple rename",
	}

	// contextualTrivialSignals indicate low-complexity work only for short descriptions
	// that do not contain substantive implementation indicators.
	contextualTrivialSignals = []string{
		"readme",
		"comment",
		"comments",
		"formatting",
		"rename",
		"tweak",
		"nit",
	}

	substantiveWorkSignals = []string{
		"implement",
		"build",
		"create",
		"design",
		"system",
		"service",
		"endpoint",
		"feature",
		"engine",
		"package",
		"module",
		"schema",
		"database",
		"table",
		"api",
		"handler",
		"middleware",
		"pipeline",
		"workflow",
		"refactor",
	}
)

// ClassifyTaskComplexity inspects task text signals (descriptions, titles, prompts)
// and deterministically classifies task complexity for model routing:
//   - Returns ComplexityHigh ("high") when architectural, concurrency, distributed,
//     security, or multi-sentence specification signals are present.
//   - Returns ComplexityLow ("low") when trivial/maintenance signals (typos, comments,
//     formatting, small doc/lint fixes) are present and no high-complexity signals match.
//   - Returns "" when neutral or empty, allowing ResolveTier to fall back cleanly to
//     the persona's default tier.
func ClassifyTaskComplexity(texts ...string) string {
	var nonEmpty []string
	for _, t := range texts {
		if trimmed := strings.TrimSpace(t); trimmed != "" {
			nonEmpty = append(nonEmpty, trimmed)
		}
	}
	if len(nonEmpty) == 0 {
		return ""
	}

	raw := strings.Join(nonEmpty, "\n")
	normalized := normalizeComplexityText(raw)
	if normalized == " " {
		return ""
	}

	// High-complexity signals always take precedence over trivial signals.
	if containsBoundedPhrase(normalized, highComplexitySignals) {
		return ComplexityHigh
	}
	if len(raw) >= longSpecCharThreshold && countSentences(raw) >= longSpecSentenceThreshold {
		return ComplexityHigh
	}

	// Trivial / low-complexity signals route down to TierFast.
	if containsBoundedPhrase(normalized, strongTrivialSignals) {
		return ComplexityLow
	}
	if len(raw) <= shortTrivialCharUpperBound &&
		containsBoundedPhrase(normalized, contextualTrivialSignals) &&
		!containsBoundedPhrase(normalized, substantiveWorkSignals) {
		return ComplexityLow
	}

	return ""
}

// normalizeComplexityText lowercases text, replaces non-alphanumeric characters
// (including punctuation, hyphens, and underscores) with single spaces, and pads
// with leading and trailing spaces for exact word-boundary phrase matching.
func normalizeComplexityText(raw string) string {
	var sb strings.Builder
	sb.Grow(len(raw) + 2)
	sb.WriteByte(' ')
	prevSpace := true
	for _, r := range strings.ToLower(raw) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			sb.WriteRune(r)
			prevSpace = false
		} else if !prevSpace {
			sb.WriteByte(' ')
			prevSpace = true
		}
	}
	if !prevSpace {
		sb.WriteByte(' ')
	}
	return sb.String()
}

func containsBoundedPhrase(paddedNormalized string, phrases []string) bool {
	for _, phrase := range phrases {
		if strings.Contains(paddedNormalized, " "+phrase+" ") {
			return true
		}
	}
	return false
}

func countSentences(raw string) int {
	count := 0
	inWord := false
	for _, r := range raw {
		switch r {
		case '.', '!', '?', ';', '\n':
			if inWord {
				count++
				inWord = false
			}
		default:
			if unicode.IsLetter(r) || unicode.IsDigit(r) {
				inWord = true
			}
		}
	}
	if inWord {
		count++
	}
	return count
}
