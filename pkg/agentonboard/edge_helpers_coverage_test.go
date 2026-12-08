package agentonboard

import (
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/objects"
)

func TestAgentOnboardExportAndSkillHelpersCoverage(t *testing.T) {
	// ClaudeCodeBootPayload (previously 0.0%).
	if got := ClaudeCodeBootPayload(); !strings.Contains(got, "Agent Boot Protocol") {
		t.Fatalf("ClaudeCodeBootPayload missing protocol header: %q", got)
	}

	// derivePersonaAgentSlug across all built-in IDs, prefix stripping, role/title/empty/prefixed cases.
	slugCases := []struct {
		name string
		obj  map[string]any
		want string
	}{
		{"tpm", map[string]any{objects.FieldKeyID: "PER-COMMUNITY-TPM"}, "zqk-tpm"},
		{"arch", map[string]any{objects.FieldKeyID: "PER-COMMUNITY-SYSTEM-ARCHITECT"}, "zqk-architect"},
		{"eng", map[string]any{objects.FieldKeyID: "PER-COMMUNITY-SOFTWARE-ENGINEER"}, "zqk-engineer"},
		{"qa", map[string]any{objects.FieldKeyID: "PER-COMMUNITY-QA-AUDITOR"}, "zqk-qa"},
		{"role", map[string]any{objects.FieldKeyID: "PER-CUSTOM-1", objects.FieldKeyRole: "Security Reviewer"}, "zqk-security-reviewer"},
		{"prefixed_role", map[string]any{objects.FieldKeyID: "PER-CUSTOM-2", objects.FieldKeyRole: "zqk-ops"}, "zqk-ops"},
		{"prefix_strip", map[string]any{objects.FieldKeyID: "PER-COMMUNITY-DATA-OPS"}, "zqk-data-ops"},
		{"title_fallback", map[string]any{objects.FieldKeyTitle: "Release Captain"}, "zqk-release-captain"},
		{"empty_fallback", map[string]any{}, "zqk-agent"},
	}
	for _, tc := range slugCases {
		if got := derivePersonaAgentSlug(tc.obj); got != tc.want {
			t.Errorf("derivePersonaAgentSlug(%s) = %q, want %q", tc.name, got, tc.want)
		}
	}

	// conciseSummaryLine: empty, short, long with spaces, long without spaces.
	if got := conciseSummaryLine("   "); got != "" {
		t.Fatalf("conciseSummaryLine blank = %q", got)
	}
	if got := conciseSummaryLine("short  summary"); got != "short summary" {
		t.Fatalf("conciseSummaryLine short = %q", got)
	}
	longSpaced := strings.Repeat("word ", 50)
	if got := conciseSummaryLine(longSpaced); !strings.HasSuffix(got, "...") || len(got) > 185 {
		t.Fatalf("conciseSummaryLine long spaced = %q", got)
	}
	longNoSpace := strings.Repeat("a", 220)
	if got := conciseSummaryLine(longNoSpace); !strings.HasSuffix(got, "...") || len(got) != 183 {
		t.Fatalf("conciseSummaryLine long no-space len=%d: %q", len(got), got)
	}

	// extractStringSlice across []string, []any, and unsupported type.
	if got := extractStringSlice([]string{"a", "b"}); len(got) != 2 {
		t.Fatalf("extractStringSlice([]string) = %v", got)
	}
	if got := extractStringSlice([]any{"a", 42, "b"}); len(got) != 2 {
		t.Fatalf("extractStringSlice([]any) = %v", got)
	}
	if got := extractStringSlice(123); got != nil {
		t.Fatalf("extractStringSlice(int) = %v, want nil", got)
	}

	// normalizeExportVendor branches.
	if got := normalizeExportVendor("  CLAUDE-CODE "); got != "claude_code" {
		t.Fatalf("normalizeExportVendor = %q", got)
	}
	if got := normalizeExportVendor(""); got != "claude_code" {
		t.Fatalf("normalizeExportVendor empty = %q", got)
	}

	// DeriveSkillSlug across slug, name, semantic ID, nanos-hex + title, nanos-hex without title, empty.
	skillSlugCases := []struct {
		name string
		obj  map[string]any
		want string
	}{
		{"explicit_slug", map[string]any{"slug": "Custom_Slug"}, "custom-slug"},
		{"name_field", map[string]any{objects.FieldKeyName: "My Skill Name"}, "my-skill-name"},
		{"semantic_id", map[string]any{objects.FieldKeyID: "ASK-COMMUNITY-ARCH-DESIGN"}, "arch-design"},
		{"nanos_with_title", map[string]any{objects.FieldKeyID: "ASK-1796500000000000000-abcdef12", objects.FieldKeyTitle: "Kernel Hygiene"}, "kernel-hygiene"},
		{"nanos_no_title", map[string]any{objects.FieldKeyID: "ASK-1796500000000000000-abcdef12"}, "1796500000000000000-abcdef12"},
		{"empty", map[string]any{}, ""},
	}
	for _, tc := range skillSlugCases {
		if got := DeriveSkillSlug(tc.obj); got != tc.want {
			t.Errorf("DeriveSkillSlug(%s) = %q, want %q", tc.name, got, tc.want)
		}
	}

	// resolveKernelSkillMeta fallbacks and RenderKernelSkillMarkdown with updated_at + custom schema_version.
	title, desc := resolveKernelSkillMeta("fallback-slug", map[string]any{})
	if title != "fallback-slug" || desc != "fallback-slug" {
		t.Fatalf("resolveKernelSkillMeta empty = (%q, %q)", title, desc)
	}
	md := RenderKernelSkillMarkdown("my-skill", map[string]any{
		objects.FieldKeyID:            "ASK-COMMUNITY-MY-SKILL",
		objects.FieldKeyTitle:         "My Skill",
		objects.FieldKeyDescription:   "Helpful --- description",
		objects.FieldKeySchemaVersion: "2.0",
		objects.FieldKeyUpdatedAt:     "2026-12-06T12:00:00Z",
	})
	if !strings.Contains(md, "name: my-skill") || !strings.Contains(md, "ASK-COMMUNITY-MY-SKILL") {
		t.Fatalf("RenderKernelSkillMarkdown unexpected output: %q", md)
	}

	// Prime helpers: StampGeneratedDirective, parseGeneratedDirective, unmarshalJSONObject, jsonDeepEqual, mergeJSONObjectWith.
	stamped := StampGeneratedDirective("body content")
	hash, body, ok := parseGeneratedDirective(stamped)
	if !ok || hash == "" || !strings.Contains(body, "body content") {
		t.Fatalf("parseGeneratedDirective failed: ok=%v hash=%q body=%q", ok, hash, body)
	}
	if _, _, ok := parseGeneratedDirective("no marker here"); ok {
		t.Fatalf("expected parseGeneratedDirective false without marker")
	}
	if _, err := unmarshalJSONObject([]byte("{bad-json")); err == nil {
		t.Fatalf("expected unmarshalJSONObject error on invalid JSON")
	}
	if jsonDeepEqual(map[string]any{"a": 1}, map[string]any{"a": 2}) {
		t.Fatalf("expected jsonDeepEqual false for differing maps")
	}
	if _, _, err := mergeJSONObjectWith([]byte("{bad-json"), "test", func(m map[string]any) (bool, error) { return false, nil }); err == nil {
		t.Fatalf("expected mergeJSONObjectWith error on invalid JSON")
	}
}
