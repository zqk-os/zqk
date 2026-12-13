package router

import (
	"testing"
)

func TestModelTier_Validation(t *testing.T) {
	t.Parallel()

	validTiers := []ModelTier{TierFast, TierStandard, TierHeavy, TierLocal, TierInherit}
	for _, tier := range validTiers {
		if !tier.Valid() {
			t.Errorf("expected tier %q to be valid", tier)
		}
		if tier.String() != string(tier) {
			t.Errorf("expected String()=%q, got %q", string(tier), tier.String())
		}
		if parsed, ok := ParseModelTier("  " + string(tier) + "  "); !ok || parsed != tier {
			t.Errorf("ParseModelTier(%q) = (%q, %v), expected (%q, true)", tier, parsed, ok, tier)
		}
	}

	invalidTiers := []ModelTier{"", "quantum", "unknown", "superfast"}
	for _, tier := range invalidTiers {
		if tier.Valid() {
			t.Errorf("expected tier %q to be invalid", tier)
		}
		if parsed, ok := ParseModelTier(string(tier)); ok || parsed != "" {
			t.Errorf("ParseModelTier(%q) = (%q, %v), expected (\"\", false)", tier, parsed, ok)
		}
	}
}

func TestClassifyModelTier_Heuristics(t *testing.T) {
	t.Parallel()

	cases := []struct {
		model    string
		expected ModelTier
	}{
		// Fast tier
		{"gemini-2.5-flash", TierFast},
		{"claude-3-haiku-20240307", TierFast},
		{"gpt-4o-mini", TierFast},
		{"llama-3-8b-instruct-turbo", TierFast},
		{"custom-fast-agent", TierFast},
		{"qwen-2.5-small", TierFast},

		// Standard tier
		{"claude-3-5-sonnet", TierStandard},
		{"gemini-1.5-pro", TierStandard},
		{"gpt-4o", TierStandard},
		{"deepseek-chat", TierStandard},
		{"unknown-vendor-standard-v1", TierStandard},
		{"", TierStandard},
		{"   ", TierStandard},

		// Heavy tier
		{"o1-preview", TierHeavy},
		{"o3-mini", TierHeavy},
		{"claude-3-opus", TierHeavy},
		{"deepseek-r1-distill", TierHeavy},
		{"qwen-qwq-32b-preview", TierHeavy},
		{"thinking-agent-v2", TierHeavy},

		// Local tier
		{"ollama/llama3:8b", TierLocal},
		{"local/deepseek-coder", TierLocal},
		{"qwen-local-14b", TierLocal},
		{"llama-3.2-3b", TierLocal},
		{"phi-3-mini", TierLocal},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.model, func(t *testing.T) {
			t.Parallel()
			got := ClassifyModelTier(tc.model)
			if got != tc.expected {
				t.Errorf("ClassifyModelTier(%q) = %q, expected %q", tc.model, got, tc.expected)
			}
		})
	}
}

func TestRegisterModelTier_Override(t *testing.T) {
	defer ClearModelTierOverrides()

	const customModel = "my-special-enterprise-model"
	if got := ClassifyModelTier(customModel); got != TierStandard {
		t.Fatalf("expected default %q, got %q", TierStandard, got)
	}

	RegisterModelTier(customModel, TierHeavy)
	if got := ClassifyModelTier(customModel); got != TierHeavy {
		t.Fatalf("expected overridden %q, got %q", TierHeavy, got)
	}

	// Verify case and whitespace insensitivity
	if got := ClassifyModelTier("  MY-SPECIAL-ENTERPRISE-MODEL  "); got != TierHeavy {
		t.Fatalf("expected case-insensitive match %q, got %q", TierHeavy, got)
	}
}

func TestResolveTier_PersonaAndComplexity(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name       string
		personaRef string
		complexity string
		expected   ModelTier
	}{
		// Persona defaults (no complexity override)
		{"engineer_default", "PER-COMMUNITY-SOFTWARE-ENGINEER", "", TierStandard},
		{"craftsman_default", "code_craftsman", "", TierStandard},
		{"architect_default", "PER-COMMUNITY-SYSTEM-ARCHITECT", "", TierHeavy},
		{"tpm_default", "PER-COMMUNITY-TPM", "", TierHeavy},
		{"security_engineer_heavy", "PER-SECURITY-ENGINEER", "", TierHeavy},
		{"qa_auditor_fast", "PER-COMMUNITY-QA-AUDITOR", "", TierFast},
		{"scout_fast", "codebase-scout", "", TierFast},
		{"readonly_fast", "read-only-reviewer", "", TierFast},
		{"triage_fast", "qa-triage", "", TierFast},
		{"local_persona", "PER-LOCAL-WORKER", "", TierLocal},
		{"empty_fallback_inherit", "", "", TierInherit},
		{"unknown_persona_inherit", "PER-CUSTOM-WIDGET", "", TierInherit},

		// Complexity overrides persona default
		{"engineer_high_escalates", "PER-COMMUNITY-SOFTWARE-ENGINEER", "high", TierHeavy},
		{"engineer_complex_escalates", "PER-COMMUNITY-SOFTWARE-ENGINEER", "complex", TierHeavy},
		{"engineer_low_downgrades", "PER-COMMUNITY-SOFTWARE-ENGINEER", "low", TierFast},
		{"architect_trivial_downgrades", "PER-COMMUNITY-SYSTEM-ARCHITECT", "trivial", TierFast},
		{"qa_medium_standard", "PER-COMMUNITY-QA-AUDITOR", "medium", TierStandard},
		{"any_local_override", "PER-COMMUNITY-SOFTWARE-ENGINEER", "local", TierLocal},
		{"any_offline_override", "PER-COMMUNITY-SYSTEM-ARCHITECT", "offline", TierLocal},
		{"explicit_inherit_override", "PER-COMMUNITY-SYSTEM-ARCHITECT", "inherit", TierInherit},
		{"unknown_complexity_uses_persona", "PER-COMMUNITY-SYSTEM-ARCHITECT", "unrecognized", TierHeavy},
		{"unknown_both_inherit", "PER-CUSTOM-WIDGET", "unrecognized", TierInherit},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := ResolveTier(tc.personaRef, tc.complexity)
			if got != tc.expected {
				t.Errorf("ResolveTier(%q, %q) = %q, expected %q", tc.personaRef, tc.complexity, got, tc.expected)
			}
		})
	}
}

func TestClassifyTaskComplexity(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		texts    []string
		expected string
	}{
		// Trivial / low-complexity signals
		{
			name:     "readme_typo_comment",
			texts:    []string{"fix a typo in a README comment"},
			expected: ComplexityLow,
		},
		{
			name:     "bump_version",
			texts:    []string{"bump version to 0.12.0 in changelog"},
			expected: ComplexityLow,
		},
		{
			name:     "small_lint_fix",
			texts:    []string{"small lint fix for unused import"},
			expected: ComplexityLow,
		},
		{
			name:     "docstring_update",
			texts:    []string{"update docstring on helper"},
			expected: ComplexityLow,
		},
		{
			name:     "simple_rename",
			texts:    []string{"rename variable foo to bar"},
			expected: ComplexityLow,
		},
		{
			name:     "formatting_fix",
			texts:    []string{"fix formatting and whitespace"},
			expected: ComplexityLow,
		},

		// High-complexity / architectural signals
		{
			name:     "storage_layer_redesign_concurrency_crash_injection",
			texts:    []string{"redesign the storage layer to support multi-writer concurrency and prove no data loss under crash injection"},
			expected: ComplexityHigh,
		},
		{
			name:     "deadlock_race_condition",
			texts:    []string{"investigate deadlock and race condition in worker pool"},
			expected: ComplexityHigh,
		},
		{
			name:     "security_audit",
			texts:    []string{"conduct a security audit of token validation"},
			expected: ComplexityHigh,
		},
		{
			name:     "cross_package_refactor",
			texts:    []string{"refactor across multiple packages to isolate state"},
			expected: ComplexityHigh,
		},
		{
			name:     "high_overrides_trivial_in_same_text",
			texts:    []string{"redesign the storage layer and fix a typo in README"},
			expected: ComplexityHigh,
		},
		{
			name: "long_multi_sentence_spec",
			texts: []string{
				"Coordinate four independent subsystems to synchronize workspace state across nodes. " +
					"Define clear ownership boundaries for each subsystem and specify retry budgets. " +
					"Ensure backward compatibility with older snapshots during rolling upgrades. " +
					"Provide deterministic telemetry counters and end-to-end verification hooks for operators.",
			},
			expected: ComplexityHigh,
		},

		// Neutral / empty -> falls back to persona default
		{
			name:     "empty",
			texts:    []string{"", "   "},
			expected: "",
		},
		{
			name:     "neutral_implement_api",
			texts:    []string{"Implement API"},
			expected: "",
		},
		{
			name:     "neutral_verify_criteria",
			texts:    []string{"Verify criteria"},
			expected: "",
		},
		{
			name:     "neutral_design_adr",
			texts:    []string{"Design ADR"},
			expected: "",
		},
		{
			name:     "no_false_positive_approve_vs_prove",
			texts:    []string{"approve the pending request"},
			expected: "",
		},
		{
			name:     "no_false_positive_implement_comment_system",
			texts:    []string{"implement user comment system"},
			expected: "",
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := ClassifyTaskComplexity(tc.texts...)
			if got != tc.expected {
				t.Errorf("ClassifyTaskComplexity(%q) = %q, expected %q", tc.texts, got, tc.expected)
			}
		})
	}
}

func TestParseModelTierCompatAndResolveComplexityTier(t *testing.T) {
	t.Parallel()

	compatCases := []struct {
		raw  string
		want ModelTier
		ok   bool
	}{
		{"fast", TierFast, true},
		{"standard", TierStandard, true},
		{"heavy", TierHeavy, true},
		{"local", TierLocal, true},
		{"inherit", TierInherit, true},
		{"tier_1_complex", TierHeavy, true},
		{"tier_2_simple", TierStandard, true},
		{"tier_1_routine", TierStandard, true},
		{"tier_3_light", TierFast, true},
		{"tier_3_simple", TierFast, true},
		{"quantum", "", false},
		{"", "", false},
	}
	for _, tc := range compatCases {
		got, ok := ParseModelTierCompat(tc.raw)
		if got != tc.want || ok != tc.ok {
			t.Errorf("ParseModelTierCompat(%q) = (%q, %v), want (%q, %v)", tc.raw, got, ok, tc.want, tc.ok)
		}
	}

	if tier, ok := ResolveComplexityTier(ComplexityHigh); !ok || tier != TierHeavy {
		t.Errorf("ResolveComplexityTier(high) = (%q, %v), want (heavy, true)", tier, ok)
	}
	if tier, ok := ResolveComplexityTier(ComplexityLow); !ok || tier != TierFast {
		t.Errorf("ResolveComplexityTier(low) = (%q, %v), want (fast, true)", tier, ok)
	}
	if _, ok := ResolveComplexityTier(""); ok {
		t.Errorf("ResolveComplexityTier('') expected false")
	}
}
