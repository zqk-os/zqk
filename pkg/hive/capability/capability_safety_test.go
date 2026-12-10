package capability

import (
	"context"
	"errors"
	"testing"
)

func TestCapabilityRegistryAndSynthesis_NilSortAndCancelledCtx(t *testing.T) {
	reg := NewRegistry()
	if err := reg.Register(nil); err == nil {
		t.Fatal("expected error for nil capability")
	}
	if err := reg.Register(StaticCapability{CapName: "   "}); err == nil {
		t.Fatal("expected error for blank capability name")
	}

	if err := reg.Register(StaticCapability{CapName: "z-cap", Allow: true}); err != nil {
		t.Fatalf("Register z-cap failed: %v", err)
	}
	if err := reg.Register(StaticCapability{CapName: "a-cap", Allow: true}); err != nil {
		t.Fatalf("Register a-cap failed: %v", err)
	}
	list := reg.List()
	if len(list) != 2 || list[0].Name() != "a-cap" || list[1].Name() != "z-cap" {
		t.Fatalf("expected sorted capability list [a-cap z-cap], got %+v", list)
	}

	cancelCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := Authorize(cancelCtx, reg, "a-cap", EvalContext{}); !errors.Is(err, ErrPolicyRejected) {
		t.Fatalf("expected ErrPolicyRejected on cancelled ctx, got %v", err)
	}

	var nilPipe *SynthesisPipeline
	if err := nilPipe.Synthesize(StaticCapability{CapName: "x"}, []string{"TST-1"}); err == nil {
		t.Fatal("expected error from nil SynthesisPipeline")
	}
	if err := NewSynthesisPipeline(nil).Synthesize(StaticCapability{CapName: "x"}, []string{"TST-1"}); err == nil {
		t.Fatal("expected error from SynthesisPipeline with nil registry")
	}
}
