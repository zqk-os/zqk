package mutation

import (
	"context"
	"errors"
	"testing"
)

func TestGateEngineSafetyGuards(t *testing.T) {
	t.Parallel()

	// Nil receiver guards.
	var nilGE *GateEngine
	nilGE.Subscribe(nil)
	if h := nilGE.History(); h != nil {
		t.Fatalf("nil History() = %v, want nil", h)
	}
	if res := nilGE.EvaluateMutation(context.Background(), KernelMutationRequest{}); res.Allowed || res.Error == nil {
		t.Fatalf("nil EvaluateMutation should fail closed, got %+v", res)
	}

	// Zero-value GateEngine fails closed.
	if res := (&GateEngine{}).EvaluateMutation(context.Background(), KernelMutationRequest{}); res.Allowed || res.Error == nil {
		t.Fatalf("zero-value EvaluateMutation should fail closed, got %+v", res)
	}

	// Nil listener must be ignored and not panic on emit.
	ge := NewGateEngine()
	ge.Subscribe(nil)

	// Canceled context fails closed.
	cctx, cancel := context.WithCancel(context.Background())
	cancel()
	res := ge.EvaluateMutation(cctx, KernelMutationRequest{
		ObjectID:      "BLI-1",
		Kind:          KindBacklogItem,
		CurrentStatus: StatusOriginated,
		TargetStatus:  StatusPlanned,
		MilestoneRefs: []string{"MIL-1"},
	})
	if res.Allowed || !errors.Is(res.Error, context.Canceled) {
		t.Fatalf("expected context.Canceled denial, got %+v", res)
	}

	// Whitespace-only MilestoneRefs must not satisfy lineage invariant.
	res = ge.EvaluateMutation(context.Background(), KernelMutationRequest{
		ObjectID:      "BLI-2",
		Kind:          KindBacklogItem,
		CurrentStatus: StatusOriginated,
		TargetStatus:  StatusPlanned,
		MilestoneRefs: []string{"", "   \t  "},
	})
	if res.Allowed || !errors.Is(res.Error, ErrIncompleteLineage) {
		t.Fatalf("expected ErrIncompleteLineage for blank MilestoneRefs, got %+v", res)
	}
}
