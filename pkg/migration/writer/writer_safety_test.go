package writer

import (
	"context"
	"testing"
)

func TestGraphWriter_NilGuardsAndNilPropertiesEmbedding(t *testing.T) {
	ctx := context.Background()

	var nilWriter *GraphWriter
	if err := nilWriter.CreateDocumentNode(ctx, "d1", "a.yaml", "x"); err == nil {
		t.Fatal("expected error for nil writer CreateDocumentNode")
	}
	if err := nilWriter.CreateEntityNode(ctx, "e1", "goal", nil, nil); err == nil {
		t.Fatal("expected error for nil writer CreateEntityNode")
	}
	if err := nilWriter.CreateRelationshipEdge(ctx, "a", "b", "REL", nil); err == nil {
		t.Fatal("expected error for nil writer CreateRelationshipEdge")
	}
	if _, err := nilWriter.CreateBatch(ctx, nil); err == nil {
		t.Fatal("expected error for nil writer CreateBatch")
	}

	noConn := NewGraphWriter(nil)
	if err := noConn.CreateEntityNode(ctx, "e1", "goal", nil, []float32{1, 2}); err == nil {
		t.Fatal("expected error for nil connection")
	}

	mock := &mockGraphConnection{}
	w := NewGraphWriter(mock)

	// Nil properties + non-nil embedding must not panic.
	if err := w.CreateEntityNode(ctx, "e1", "goal", nil, []float32{0.5, 0.25}); err != nil {
		t.Fatalf("CreateEntityNode(nil props, embedding) failed: %v", err)
	}
	if len(mock.nodesCreated) != 1 || mock.nodesCreated[0].Properties["embedding"] == nil {
		t.Fatalf("expected embedding on created node, got %+v", mock.nodesCreated)
	}

	// Caller properties map must not be mutated when embedding is added.
	callerProps := map[string]any{"title": "Goal 1"}
	if err := w.CreateEntityNode(ctx, "e2", "goal", callerProps, []float32{1.0}); err != nil {
		t.Fatalf("CreateEntityNode failed: %v", err)
	}
	if _, mutated := callerProps["embedding"]; mutated {
		t.Fatal("CreateEntityNode mutated caller properties map")
	}
}
