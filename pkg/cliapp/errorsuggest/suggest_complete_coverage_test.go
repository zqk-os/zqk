package errorsuggest

import (
	"strings"
	"testing"
)

func TestErrorSuggest_BeginnerAndEdgeBranches(t *testing.T) {
	beginner := Options{ExperienceLevel: ExperienceBeginner}
	terse := Options{ExperienceLevel: ExperienceExpert}

	if got := suggestProjectRootNotFound(beginner); !strings.Contains(got, "--project-name") {
		t.Fatalf("beginner root hint=%q", got)
	}
	if got := suggestValidation("field invalid", Options{CommandPath: "zqk object promote", ExperienceLevel: ExperienceBeginner}); !strings.Contains(got, "lifecycle preconditions") {
		t.Fatalf("beginner promote hint=%q", got)
	}
	if got := suggestValidation("owner_ref is required", terse); !strings.Contains(got, "try --dry-run") {
		t.Fatalf("terse required validation hint=%q", got)
	}
	if got := suggestValidation("bad value", beginner); !strings.Contains(got, "--relaxed") {
		t.Fatalf("beginner validation hint=%q", got)
	}
	if got := suggestPermission(beginner); !strings.Contains(got, "not allowed for your role") {
		t.Fatalf("beginner permission hint=%q", got)
	}
	if got := suggestUnknownCommandOrFlag("unknown flag: --nope", beginner); !strings.Contains(got, "Run with --help") {
		t.Fatalf("beginner unknown flag hint=%q", got)
	}
	if got := extractUnknownFlagName("unknown flag:   "); got != "" {
		t.Fatalf("expected empty unknown flag name, got %q", got)
	}
	if got := suggestRequired(beginner); !strings.Contains(got, "Use --help for usage") {
		t.Fatalf("beginner required hint=%q", got)
	}

	// Default() lazily initializes when defaultSvc is nil.
	orig := defaultSvc
	t.Cleanup(func() { defaultSvc = orig })
	defaultSvc = nil
	if Default() == nil {
		t.Fatalf("expected Default() to initialize non-nil service")
	}
}
