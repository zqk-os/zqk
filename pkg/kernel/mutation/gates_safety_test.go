package mutation

import (
	"context"
	"testing"
)

func TestGateEngine_NilListenerReceiverAndCancelledCtx(t *testing.T) {
	var nilGE *GateEngine
	nilGE.Subscribe(nil)
	if nilGE.History() != nil {
		t.Fatal("expected nil history from nil GateEngine")
	}
	res := nilGE.EvaluateMutation(context.Background(), KernelMutationRequest{ObjectID: "BLI-1"})
	if res.Allowed || res.Error == nil {
		t.Fatalf("expected fail-closed result from nil GateEngine, got %+v", res)
	}

	ge := NewGateEngine()
	// Nil listener must be ignored instead of panicking during emit.
	ge.Subscribe(nil)

	cancelCtx, cancel := context.WithCancel(context.Background())
	cancel()
	cancelledRes := ge.EvaluateMutation(cancelCtx, KernelMutationRequest{
		ObjectID:      "BLI-1",
		Kind:          KindBacklogItem,
		CurrentStatus: StatusConceptual,
		TargetStatus:  StatusOriginated,
	})
	if cancelledRes.Allowed || cancelledRes.Error == nil {
		t.Fatalf("expected fail-closed result on cancelled ctx, got %+v", cancelledRes)
	}
}
