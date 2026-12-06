package agent

import (
	"testing"
)

func TestValidateAndBuildSkillSlug_SecurityBoundaries(t *testing.T) {
	valid := []struct {
		in   string
		want string
	}{
		{"codebase-indexing", "codebase-indexing"},
		{"Codebase Indexing", "codebase-indexing"},
		{"ast_audit.v1", "ast_audit.v1"},
	}
	for _, tc := range valid {
		got, err := validateAndBuildSkillSlug(tc.in)
		if err != nil {
			t.Fatalf("expected %q to be valid, got err: %v", tc.in, err)
		}
		if got != tc.want {
			t.Fatalf("validateAndBuildSkillSlug(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	rejected := []string{
		"",
		"   ",
		".",
		"..",
		"../evil",
		"../../.git/hooks/pre-commit",
		`..\evil`,
		"a/b",
		"-leading-dash",
		".hidden",
		"cap;rm -rf /",
		"cap\x00null",
	}
	for _, bad := range rejected {
		if got, err := validateAndBuildSkillSlug(bad); err == nil {
			t.Fatalf("expected %q to be rejected, got slug %q", bad, got)
		}
	}
}
