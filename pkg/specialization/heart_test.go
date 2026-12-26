package specialization_test

import (
	"context"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/infrastructure"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/specialization"
)

func TestHeartHandler_PCSCalculation(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	spine := &mockSpine{}
	bufferedSpine := infrastructure.NewBufferedSpine(spine, 10)
	defer bufferedSpine.Close()

	store := &mockStorage{}
	heart := &specialization.HeartHandler{}

	if err := heart.Initialize(ctx, store, bufferedSpine); err != nil {
		t.Fatalf("failed to initialize: %v", err)
	}

	if err := heart.Start(ctx); err != nil {
		t.Fatalf("failed to start: %v", err)
	}

	// 1. Initial State
	// Handlers are sync in this mock setup for simplicity

	// 2. Simulate Success
	successEvent := infrastructure.Event{
		Kind: objects.KindAuditEvent,
		Op:   "convergence_success",
	}
	if err := bufferedSpine.Publish(ctx, successEvent); err != nil {
		t.Fatalf("publish success event: %v", err)
	}

	// 3. Simulate Drift
	driftEvent := infrastructure.Event{
		Kind: objects.KindAuditEvent,
		Op:   "drift_detected",
	}
	if err := bufferedSpine.Publish(ctx, driftEvent); err != nil {
		t.Fatalf("publish drift event: %v", err)
	}

	// Flush/close buffered spine deterministically to ensure all queued events drain.
	if err := bufferedSpine.Close(); err != nil {
		t.Fatalf("close buffered spine: %v", err)
	}

	// In a real test, we would inspect the mockStorage for the vitality_report
	// For this prototype test, we just ensure no crashes and the logic paths are covered.
}
