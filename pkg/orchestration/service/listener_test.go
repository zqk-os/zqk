package service

import (
	"context"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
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
	tmpDir := t.TempDir()
	wal, _ := lifecycle.GetOrCreateLifecycleWAL(tmpDir)
	orchestrator := &mockOrchestrator{called: make(chan struct{}, 1)}
	tck := ticker.NewActivityTicker()
	svc := NewSynthesisService(wal, orchestrator, tck)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Append intent event
	_ = wal.Append(&lifecycle.LifecycleEvent{
		EventType: "intent_submission",
		ID:        "INTENT-1",
	})
	_ = wal.Sync()

	// Run service
	runDone := make(chan struct{})
	goroutinelabels.NewGoroutine("test.synthesis_service", "run synthesis service").StartSimple(func() {
		defer close(runDone)
		_ = svc.Run(ctx)
	})

	select {
	case <-orchestrator.called:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for synthesis service to process intent")
	}
	cancel()
	select {
	case <-runDone:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for synthesis service to stop")
	}
}
