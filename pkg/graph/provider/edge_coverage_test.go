package provider

import (
	"context"
	"testing"
)

func TestMockConnection_ListEdgesFiltersAndTxDeleteEdge(t *testing.T) {
	ctx := context.Background()
	p := NewMockGraphProvider()
	pool, err := p.CreatePool(ctx, ConnectionConfig{MaxConns: 5})
	if err != nil {
		t.Fatalf("CreatePool failed: %v", err)
	}
	t.Cleanup(func() { _ = pool.Close() })
	conn, err := pool.GetConnection(ctx)
	if err != nil {
		t.Fatalf("GetConnection failed: %v", err)
	}
	t.Cleanup(func() { _ = pool.ReturnConnection(conn) })

	_ = conn.CreateNode(ctx, Node{ID: "A", Labels: []string{"Goal"}})
	_ = conn.CreateNode(ctx, Node{ID: "B", Labels: []string{"Req"}})
	_ = conn.CreateNode(ctx, Node{ID: "C", Labels: []string{"Req"}})

	_ = conn.CreateEdge(ctx, Edge{FromID: "A", ToID: "B", Type: "OWNS", Properties: map[string]any{"weight": 1}})
	_ = conn.CreateEdge(ctx, Edge{FromID: "A", ToID: "C", Type: "DEPENDS", Properties: map[string]any{"weight": 2}})
	_ = conn.CreateEdge(ctx, Edge{FromID: "B", ToID: "C", Type: "OWNS", Properties: map[string]any{"weight": 1}})

	// Filter by FromID, ToID, Type, and Properties match/mismatch.
	edges, err := conn.ListEdges(ctx, EdgeFilter{
		FromID:     "A",
		ToID:       "B",
		Type:       "OWNS",
		Properties: map[string]any{"weight": 1},
	})
	if err != nil || len(edges) != 1 {
		t.Fatalf("ListEdges(exact) = (%d, %v), want 1", len(edges), err)
	}

	none, err := conn.ListEdges(ctx, EdgeFilter{
		FromID:     "A",
		Properties: map[string]any{"weight": 999},
	})
	if err != nil || len(none) != 0 {
		t.Fatalf("ListEdges(mismatch prop) = (%d, %v), want 0", len(none), err)
	}

	// DeleteEdge inside an open transaction.
	tx, err := conn.BeginTransaction(ctx)
	if err != nil {
		t.Fatalf("BeginTransaction failed: %v", err)
	}
	if err := conn.DeleteEdge(ctx, "A", "B", "OWNS"); err != nil {
		t.Fatalf("DeleteEdge in tx failed: %v", err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatalf("tx.Commit failed: %v", err)
	}
}

func TestVertexLabelIndex_EdgeCases(t *testing.T) {
	idx := NewVertexLabelIndex()
	idx.RemoveNode("")
	idx.RemoveNode("missing")

	idx.IndexNode(&Node{ID: "N1", Labels: []string{"Goal"}})
	idx.IndexNode(&Node{ID: "N2", Labels: []string{"Goal"}})

	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := idx.LookupByLabel(canceledCtx, "Goal", 10); err == nil {
		t.Fatal("expected error for canceled context")
	}
	if _, err := idx.LookupByLabel(context.Background(), "", 10); err == nil {
		t.Fatal("expected error for empty label")
	}

	// Bound smaller than total count truncates result; bound <= 0 uses default.
	limited, err := idx.LookupByLabel(context.Background(), "Goal", 1)
	if err != nil || len(limited) != 1 {
		t.Fatalf("LookupByLabel(bound=1) = (%d, %v), want 1", len(limited), err)
	}
	all, err := idx.LookupByLabel(context.Background(), "Goal", 0)
	if err != nil || len(all) != 2 {
		t.Fatalf("LookupByLabel(bound=0) = (%d, %v), want 2", len(all), err)
	}

	idx.RemoveNode("N1")
	idx.RemoveNode("N2")
	miss, err := idx.LookupByLabel(context.Background(), "Goal", 10)
	if err != nil || len(miss) != 0 {
		t.Fatalf("LookupByLabel(after remove) = (%d, %v), want 0", len(miss), err)
	}
}

func TestMockStore_PersistAndReloadFromDisk(t *testing.T) {
	ctx := context.Background()
	tmpRoot := t.TempDir()
	t.Setenv("ZQK_PROJECT_ROOT", tmpRoot)

	p1 := NewMockGraphProvider()
	pool1, err := p1.CreatePool(ctx, ConnectionConfig{MaxConns: 2})
	if err != nil {
		t.Fatalf("CreatePool 1: %v", err)
	}
	conn1, err := pool1.GetConnection(ctx)
	if err != nil {
		t.Fatalf("GetConnection 1: %v", err)
	}
	if err := conn1.CreateNode(ctx, Node{ID: "P1", Labels: []string{"Goal"}}); err != nil {
		t.Fatalf("CreateNode P1: %v", err)
	}
	if err := conn1.CreateNode(ctx, Node{ID: "P2", Labels: []string{"Req"}}); err != nil {
		t.Fatalf("CreateNode P2: %v", err)
	}
	if err := conn1.CreateEdge(ctx, Edge{FromID: "P1", ToID: "P2", Type: "OWNS"}); err != nil {
		t.Fatalf("CreateEdge: %v", err)
	}
	_ = pool1.ReturnConnection(conn1)
	_ = pool1.Close()

	// Fresh store reloads persisted nodes and edges from disk and re-indexes accelerator.
	reloaded := NewMockStore()
	if _, ok := reloaded.nodes["P1"]; !ok {
		t.Fatal("expected P1 to be reloaded from disk")
	}
	if len(reloaded.edges) != 1 {
		t.Fatalf("expected 1 reloaded edge, got %d", len(reloaded.edges))
	}
}
