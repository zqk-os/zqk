package writer

import (
	"context"
	"testing"

	"github.com/zqk-os/zqk/pkg/graph/provider"
)

func TestGraphWriter_CreateEntityNodeEmbeddingAndBatch(t *testing.T) {
	conn := &mockGraphConnection{}
	w := NewGraphWriter(conn)

	emb := []float32{0.25, 0.75}
	props := map[string]any{"title": "embedded"}
	if err := w.CreateEntityNode(context.Background(), "BLI-1", "backlog_item", props, emb); err != nil {
		t.Fatalf("CreateEntityNode with embedding failed: %v", err)
	}
	if len(conn.nodesCreated) != 1 {
		t.Fatalf("nodesCreated = %d, want 1", len(conn.nodesCreated))
	}
	if _, ok := conn.nodesCreated[0].Properties["embedding"]; !ok {
		t.Fatal("expected embedding property to be attached")
	}

	if _, err := w.CreateBatch(context.Background(), []provider.Operation{}); err != nil {
		t.Fatalf("CreateBatch failed: %v", err)
	}
}
