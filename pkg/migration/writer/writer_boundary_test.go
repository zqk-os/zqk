package writer

import (
	"context"
	"testing"

	"github.com/zqk-os/zqk/pkg/graph/provider"
)

func TestGraphWriter_BoundaryCases(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	conn := &mockGraphConnection{}
	w := NewGraphWriter(conn)

	// CreateEntityNode with non-nil embedding attaches embedding property.
	props := map[string]any{"title": "Vector Node"}
	emb := []float32{0.1, 0.2, 0.3}
	if err := w.CreateEntityNode(ctx, "BLI-100", "backlog_item", props, emb); err != nil {
		t.Fatalf("CreateEntityNode with embedding failed: %v", err)
	}
	if len(conn.nodesCreated) != 1 {
		t.Fatalf("expected 1 node created, got %d", len(conn.nodesCreated))
	}
	if _, ok := conn.nodesCreated[0].Properties["embedding"]; !ok {
		t.Fatal("expected embedding property to be attached")
	}

	// CreateRelationshipEdge with nil properties initializes empty map.
	if err := w.CreateRelationshipEdge(ctx, "BLI-100", "REQ-1", "SATISFIES", nil); err != nil {
		t.Fatalf("CreateRelationshipEdge nil props failed: %v", err)
	}
	if len(conn.edgesCreated) != 1 || conn.edgesCreated[0].Properties == nil {
		t.Fatalf("expected non-nil initialized properties on edge, got %+v", conn.edgesCreated)
	}

	// CreateHASSOURCEEdge delegates to CreateRelationshipEdge with HAS_SOURCE.
	if err := w.CreateHASSOURCEEdge(ctx, "BLI-100", "doc_BLI-100"); err != nil {
		t.Fatalf("CreateHASSOURCEEdge failed: %v", err)
	}
	if len(conn.edgesCreated) != 2 || conn.edgesCreated[1].Type != "HAS_SOURCE" {
		t.Fatalf("expected HAS_SOURCE edge, got %+v", conn.edgesCreated)
	}

	// CreateBatch delegates to ExecuteBatch.
	res, err := w.CreateBatch(ctx, []provider.Operation{{}})
	if err != nil || res == nil || res.SuccessCount != 1 {
		t.Fatalf("CreateBatch = (%+v, %v), want SuccessCount=1", res, err)
	}

	// toLabel delegates to provider.ToLabel.
	if got := toLabel("priority_plan"); got != "PriorityPlan" {
		t.Fatalf("toLabel(priority_plan) = %q, want PriorityPlan", got)
	}
}
