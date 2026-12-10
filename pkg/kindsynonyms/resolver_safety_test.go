package kindsynonyms

import (
	"strings"
	"testing"
)

func TestResolver_RejectsCanonicalKindAsSynonym(t *testing.T) {
	t.Parallel()

	r := NewResolver()
	err := r.Register("goal", "milestone")
	if err == nil || !strings.Contains(err.Error(), "canonical kind") {
		t.Fatalf("expected canonical-kind conflict error, got %v", err)
	}
	for _, alias := range r.AliasesForKind("goal") {
		if alias == "milestone" {
			t.Fatal("failed Register must not pollute kindToAliases with canonical kind")
		}
	}
}

func TestResolver_NilAndZeroValueSafety(t *testing.T) {
	t.Parallel()

	var nilR *Resolver
	if err := nilR.Register("goal", "g"); err == nil {
		t.Fatal("expected error for nil Resolver.Register")
	}
	if got := nilR.ResolveKind("  Goal  "); got != "goal" {
		t.Fatalf("expected normalized pass-through on nil Resolver, got %q", got)
	}
	if _, err := nilR.ResolveKindStrict("goal"); err == nil {
		t.Fatal("expected error for nil Resolver.ResolveKindStrict")
	}
	if nilR.IsCanonical("goal") {
		t.Fatal("expected IsCanonical=false on nil Resolver")
	}
	if len(nilR.AliasesForKind("goal")) != 0 {
		t.Fatal("expected empty aliases on nil Resolver")
	}
	if len(nilR.AllCanonicalKinds()) != 0 {
		t.Fatal("expected empty canonical kinds on nil Resolver")
	}

	var zeroR Resolver
	if err := zeroR.Register("custom_kind", "ck"); err != nil {
		t.Fatalf("zero-value Resolver.Register failed: %v", err)
	}
	if got := zeroR.ResolveKind("ck"); got != "custom_kind" {
		t.Fatalf("expected custom_kind, got %q", got)
	}
}
