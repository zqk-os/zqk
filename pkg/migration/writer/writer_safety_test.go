package writer

import (
	"context"
	"testing"

	"github.com/zqk-os/zqk/pkg/graph/provider"
)

func TestGraphWriter_NilGuardsAndPropertiesClone(t *testing.T) {
	var nilWriter *GraphWriter
	if err := nilWriter.CreateDocumentNode(context.Background(), "d1", "f.yaml", "c"); err == nil {
		t.Fatal("expected error for nil GraphWriter")
	}
	if err := nilWriter.CreateEntityNode(context.Background(), "e1", "goal", nil, []float32{1.0}); err == nil {
		t.Fatal("expected error for nil GraphWriter in CreateEntityNode")
	}
	if err := nilWriter.CreateRelationshipEdge(context.Background(), "a", "b", "REL", nil); err == nil {
		t.Fatal("expected error for nil GraphWriter in CreateRelationshipEdge")
	}
	if _, err := nilWriter.CreateBatch(context.Background(), nil); err == nil {
		t.Fatal("expected error for nil GraphWriter in CreateBatch")
	}

	wNilConn := NewGraphWriter(nil)
	if err := wNilConn.CreateEntityNode(nil, "e1", "goal", nil, []float32{1.0}); err == nil {
		t.Fatal("expected error for nil conn/ctx")
	}

	// Verify CreateEntityNode handles nil properties + non-nil embedding without panicking,
	// and does not mutate caller's properties map.
	mockConn := &mockGraphConnection{}
	w := NewGraphWriter(mockConn)

	if err := w.CreateEntityNode(context.Background(), "e1", "goal", nil, []float32{0.5}); err != nil {
		t.Fatalf("CreateEntityNode with nil properties and embedding failed: %v", err)
	}
	callerProps := map[string]any{"title": "keep-clean"}
	if err := w.CreateEntityNode(context.Background(), "e2", "goal", callerProps, []float32{0.25}); err != nil {
		t.Fatalf("CreateEntityNode with callerProps and embedding failed: %v", err)
	}
	if _, mutated := callerProps["embedding"]; mutated {
		t.Fatal("CreateEntityNode must not mutate caller properties map")
	}
	if err := w.CreateEntityNode(nil, "e3", "goal", nil, nil); err == nil {
		t.Fatal("expected error for nil ctx")
	}
	var ops []provider.Operation
	if _, err := w.CreateBatch(nil, ops); err == nil {
		t.Fatal("expected error for nil ctx in CreateBatch")
	}
}
