package specialization

import (
	"context"
	"testing"

	"github.com/zqk-os/zqk/pkg/infrastructure"
	"github.com/zqk-os/zqk/pkg/objects"
)

func TestMuscleHandler_ClonesEventPayloadOnFastTrack(t *testing.T) {
	t.Parallel()

	spine := infrastructure.NewShadowSpine(nil)
	h := &MuscleHandler{}
	if err := h.Initialize(context.Background(), nil, spine); err != nil {
		t.Fatalf("Initialize failed: %v", err)
	}

	origPayload := map[string]any{
		objects.FieldKeyTitle:        "P1 incident",
		objects.FieldKeyPriorityTier: "P1",
		objects.FieldKeyStatus:       "planned",
	}
	ev := infrastructure.Event{
		ObjectID: "BLI-1",
		Kind:     objects.KindBacklogItem,
		Op:       "propose",
		Payload:  origPayload,
	}
	if err := h.handleBacklogProposal(context.Background(), ev); err != nil {
		t.Fatalf("handleBacklogProposal failed: %v", err)
	}
	if origPayload[objects.FieldKeyStatus] != "planned" {
		t.Fatalf("handleBacklogProposal mutated caller payload in-place: got status %v", origPayload[objects.FieldKeyStatus])
	}
	shadow := spine.GetShadowEvents()
	if len(shadow) != 1 || shadow[0].Payload[objects.FieldKeyStatus] != "in_progress" {
		t.Fatalf("expected published execute event with cloned status=in_progress, got %+v", shadow)
	}
}

func TestHandlers_NilReceiversAndUninitializedGuards(t *testing.T) {
	t.Parallel()

	ctx := context.Background()

	var nilHeart *HeartHandler
	if err := nilHeart.Initialize(ctx, nil, nil); err == nil {
		t.Fatal("expected error for nil HeartHandler.Initialize")
	}
	if err := nilHeart.Start(ctx); err == nil {
		t.Fatal("expected error for nil HeartHandler.Start")
	}
	if err := (&HeartHandler{}).Start(ctx); err == nil {
		t.Fatal("expected error for HeartHandler.Start with nil spine")
	}
	if err := (&HeartHandler{}).handleAuditEvent(ctx, infrastructure.Event{Op: "convergence_success"}); err != nil {
		t.Fatalf("expected HeartHandler.handleAuditEvent with nil store to not panic/error, got %v", err)
	}

	var nilMuscle *MuscleHandler
	if err := nilMuscle.Initialize(ctx, nil, nil); err == nil {
		t.Fatal("expected error for nil MuscleHandler.Initialize")
	}
	if err := (&MuscleHandler{}).Start(ctx); err == nil {
		t.Fatal("expected error for MuscleHandler.Start with nil spine")
	}

	var nilNeuron *NeuronHandler
	if err := nilNeuron.Initialize(ctx, nil, nil); err == nil {
		t.Fatal("expected error for nil NeuronHandler.Initialize")
	}
	if err := (&NeuronHandler{}).Start(ctx); err == nil {
		t.Fatal("expected error for NeuronHandler.Start with nil spine")
	}
	if err := (&NeuronHandler{}).handleConvergenceUpdate(ctx, infrastructure.Event{}); err != nil {
		t.Fatalf("expected uninitialized NeuronHandler.handleConvergenceUpdate to not panic, got %v", err)
	}

	var nilShield *ShieldedHandler
	if err := nilShield.Initialize(ctx, nil, nil); err == nil {
		t.Fatal("expected error for nil ShieldedHandler.Initialize")
	}
	if err := nilShield.Start(ctx); err == nil {
		t.Fatal("expected error for nil ShieldedHandler.Start")
	}
	if err := nilShield.Stop(); err != nil {
		t.Fatalf("expected nil ShieldedHandler.Stop to return nil, got %v", err)
	}
	if evs := nilShield.GetShadowEvents(); evs != nil {
		t.Fatalf("expected nil shadow events for nil ShieldedHandler, got %v", evs)
	}
	if err := NewShieldedHandler(nil).Initialize(ctx, nil, nil); err == nil {
		t.Fatal("expected error for ShieldedHandler with nil inner")
	}
}
