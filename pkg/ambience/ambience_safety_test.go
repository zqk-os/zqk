package ambience

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/metricsrecording"
)

func TestSignalAggregator_NilMeshAndNonPositiveWindow(t *testing.T) {
	t.Parallel()

	var nilAgg *SignalAggregator
	if err := nilAgg.Start(context.Background()); err == nil {
		t.Fatal("expected error for nil SignalAggregator")
	}

	noMesh := NewSignalAggregator(nil, 0, 0)
	if err := noMesh.Start(context.Background()); err == nil {
		t.Fatal("expected error for nil mesh")
	}

	mesh := NewInMemoryEventMesh()
	agg := NewSignalAggregator(mesh, 0, 0)
	if err := agg.Start(nil); err != nil { //nolint:staticcheck // testing nil context guard
		t.Fatalf("expected non-positive window and nil context to be handled safely, got: %v", err)
	}
	if err := agg.Stop(); err != nil {
		t.Fatalf("Stop failed: %v", err)
	}
}

func TestInMemoryEventMesh_NilContextAndDuplicateTypeCleanup(t *testing.T) {
	t.Parallel()

	mesh := NewInMemoryEventMesh()
	if err := mesh.Publish(nil, AmbientEvent{ID: "e1", Type: EventFileModified}); err != nil { //nolint:staticcheck // testing nil context guard
		t.Fatalf("Publish(nil, ...) failed: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	ch, err := mesh.Subscribe(ctx, []EventType{EventFileModified, EventFileModified, EventTestFailed})
	if err != nil {
		t.Fatalf("Subscribe failed: %v", err)
	}
	if ch == nil {
		t.Fatal("expected non-nil subscriber channel")
	}

	// Only 1 subscriber entry should be registered for EventFileModified despite duplicate input.
	mesh.mu.RLock()
	gotBefore := len(mesh.subscribers[EventFileModified])
	mesh.mu.RUnlock()
	if gotBefore != 1 {
		t.Fatalf("expected deduplicated subscriber count 1, got %d", gotBefore)
	}

	cancel()
	require.Eventually(t, func() bool {
		mesh.mu.RLock()
		n := len(mesh.subscribers[EventFileModified])
		mesh.mu.RUnlock()
		return n == 0
	}, 2*time.Second, 10*time.Millisecond, "expected subscriber to be cleaned up after context cancellation")
}

func TestFSEventsEngine_NilMeshAndNilContext(t *testing.T) {
	t.Parallel()

	var nilEngine *FSEventsEngine
	if err := nilEngine.Start(context.Background()); err == nil {
		t.Fatal("expected error for nil FSEventsEngine")
	}

	noMesh := NewFSEventsEngine(nil)
	if err := noMesh.Start(context.Background()); err == nil {
		t.Fatal("expected error for nil mesh")
	}

	mesh := NewInMemoryEventMesh()
	engine := NewFSEventsEngine(mesh)
	if err := engine.Start(nil); err != nil { //nolint:staticcheck // testing nil context guard
		t.Fatalf("Start(nil) failed: %v", err)
	}
	if err := engine.Stop(); err != nil {
		t.Fatalf("Stop failed: %v", err)
	}
}

func TestInMemoryEventMesh_EventSourcingMarkdownAndPayloads(t *testing.T) {
	metricsrecording.EnterAllowAsyncAuditMetricsEvents()
	defer metricsrecording.LeaveAllowAsyncAuditMetricsEvents()

	mesh := NewInMemoryEventMesh()
	mesh.EnableEventSourcing(t.TempDir(), pkgctx.NewSystemSecurityContext())

	events := []AmbientEvent{
		{ID: "e-md", Type: EventFileModified, URI: "docs/guide.md", Timestamp: time.Now().Unix(), Payload: []byte(`{"ok":true}`)},
		{ID: "e-yaml", Type: EventFileModified, URI: "spec.yaml", Timestamp: time.Now().Unix(), Payload: []byte("raw-non-json")},
	}
	for _, ev := range events {
		if err := mesh.Publish(context.Background(), ev); err != nil {
			t.Fatalf("Publish(%s) failed: %v", ev.ID, err)
		}
	}
	mesh.WaitForAudits()
}
