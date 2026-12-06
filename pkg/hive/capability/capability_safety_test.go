package capability

import (
	"context"
	"errors"
	"testing"
)

func TestCapabilitySafetyGuardsAndDeterministicList(t *testing.T) {
	t.Parallel()

	reg := NewRegistry()
	if err := reg.Register(nil); err == nil {
		t.Fatal("Register(nil) expected error, got nil")
	}
	if err := reg.Register(StaticCapability{CapName: "   "}); err == nil {
		t.Fatal("Register(blank name) expected error, got nil")
	}

	for _, name := range []string{"zeta", "alpha", "mid"} {
		if err := reg.Register(StaticCapability{CapName: " " + name + " ", Allow: true}); err != nil {
			t.Fatalf("Register(%q) unexpected error: %v", name, err)
		}
	}

	// Trimmed Get & Authorize with nil ctx.
	if _, err := reg.Get("  alpha  "); err != nil {
		t.Fatalf("Get(trimmed) unexpected error: %v", err)
	}
	if err := Authorize(context.TODO(), reg, "alpha", EvalContext{}); err != nil {
		t.Fatalf("Authorize(alpha) unexpected error: %v", err)
	}
	//lint:ignore SA1012 intentionally testing nil context fallback
	if err := Authorize(nil, reg, "alpha", EvalContext{}); err != nil {
		t.Fatalf("Authorize(nil ctx) unexpected error: %v", err)
	}

	// Deterministic sorted List order.
	list := reg.List()
	if len(list) != 3 {
		t.Fatalf("expected 3 capabilities, got %d", len(list))
	}
	if list[0].Name() != " alpha " || list[1].Name() != " mid " || list[2].Name() != " zeta " {
		t.Fatalf("List() not sorted deterministically: %q, %q, %q", list[0].Name(), list[1].Name(), list[2].Name())
	}

	// Nil SynthesisPipeline and nil registry guards.
	var nilPipe *SynthesisPipeline
	if err := nilPipe.Synthesize(StaticCapability{CapName: "x"}, []string{"TST-1"}); err == nil {
		t.Fatal("nil SynthesisPipeline.Synthesize expected error")
	}
	if err := NewSynthesisPipeline(nil).Synthesize(StaticCapability{CapName: "x"}, []string{"TST-1"}); err == nil {
		t.Fatal("SynthesisPipeline(nil registry) expected error")
	}
	if err := NewSynthesisPipeline(reg).Synthesize(nil, []string{"TST-1"}); err == nil {
		t.Fatal("SynthesisPipeline.Synthesize(nil cap) expected error")
	}
	if err := NewSynthesisPipeline(reg).Synthesize(StaticCapability{CapName: "y"}, []string{"   "}); !errors.Is(err, ErrTestCaseRequired) {
		t.Fatalf("expected ErrTestCaseRequired, got %v", err)
	}
}
