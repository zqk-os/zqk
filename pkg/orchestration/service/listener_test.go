package service

import (
	"context"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/lifecycle"
	"github.com/zqk-os/zqk/pkg/orchestration"
	"github.com/zqk-os/zqk/pkg/orchestration/ticker"
)

type mockOrchestrator struct {
	called chan struct{}
}

func (m *mockOrchestrator) ProcessIntent(ctx context.Context, intent orchestration.RawIntent) (orchestration.CapabilityRef, error) {
	if m.called != nil {
		select {
		case m.called <- struct{}{}:
		default:
		}
	}
	return orchestration.CapabilityRef{ID: "test-cap"}, nil
}

func TestSynthesisService(t *testing.T) {
	wal, err := lifecycle.GetOrCreateLifecycleWAL(t.TempDir())
	if err != nil {
		t.Fatalf("GetOrCreateLifecycleWAL: %v", err)
	}
	orchestrator := &mockOrchestrator{called: make(chan struct{}, 1)}
	tck := ticker.NewActivityTicker()
	svc := NewSynthesisService(wal, orchestrator, tck)

	seedWALEvents(t, wal, &lifecycle.LifecycleEvent{
		EventType: orchestration.LogKeyIntentSubmission,
		ID:        "INTENT-1",
	})

	cancel, errCh := startCancelableService(t, svc, "run synthesis service")

	select {
	case <-orchestrator.called:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for synthesis service to process intent")
	}
	cancel()
	awaitServiceStop(t, errCh, 2*time.Second, context.Canceled)
}
