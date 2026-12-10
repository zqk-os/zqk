package graph_test

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/semantic/graph"
)

func TestIndexedGraphStorage_ConcurrentFullScanAndDefensiveCloning(t *testing.T) {
	store := graph.NewIndexedGraphStorage()
	store.AddNode("n3", "Goal", map[string]any{"status": "open"})
	store.AddNode("n1", "Goal", map[string]any{"status": "open"})
	store.AddNode("n2", "Goal", map[string]any{"status": "open"})
	store.AddEdge("n1", "LINKS", "n2")

	// Returned node map and edge slice must be cloned copies.
	gotNode, ok := store.GetNode("n1")
	if !ok {
		t.Fatal("expected n1 to exist")
	}
	gotNode["status"] = "mutated"
	freshNode, _ := store.GetNode("n1")
	if freshNode["status"] != "open" {
		t.Fatalf("expected defensive clone in GetNode, got mutated status=%v", freshNode["status"])
	}

	gotEdges := store.GetOutboundEdges("n1", "")
	gotEdges[0].Relation = "MUTATED"
	freshEdges := store.GetOutboundEdges("n1", "")
	if freshEdges[0].Relation != "LINKS" {
		t.Fatalf("expected defensive clone in GetOutboundEdges, got %q", freshEdges[0].Relation)
	}

	planner := graph.NewQueryPlanner()
	plan, err := planner.Plan(context.Background(), &graph.QueryAST{
		StartNode: graph.NodePattern{Variable: "g", Kind: "Goal"},
	})
	if err != nil {
		t.Fatalf("Plan failed: %v", err)
	}

	engine := graph.NewTraversalEngine(graph.DefaultTraversalOptions())

	// Concurrent OpFullScan executions must be race-free and deterministically ordered.
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		goroutinelabels.NewGoroutine("pkg/semantic/graph", "concurrent_fullscan_test").StartSimple(func() {
			defer wg.Done()
			res, execErr := engine.Execute(context.Background(), plan, store)
			if execErr != nil {
				t.Errorf("Execute failed: %v", execErr)
				return
			}
			if res.TotalMatched != 3 {
				t.Errorf("expected 3 matched paths, got %d", res.TotalMatched)
				return
			}
			if res.MatchedPaths[0][0]["id"] != "n1" || res.MatchedPaths[1][0]["id"] != "n2" || res.MatchedPaths[2][0]["id"] != "n3" {
				t.Errorf("expected deterministic order [n1 n2 n3], got [%v %v %v]",
					res.MatchedPaths[0][0]["id"], res.MatchedPaths[1][0]["id"], res.MatchedPaths[2][0]["id"])
			}
		})
	}
	wg.Wait()

	// Nil storage & cancelled ctx guards.
	if _, err := engine.Execute(context.Background(), plan, nil); !errors.Is(err, graph.ErrInvalidQueryPattern) {
		t.Fatalf("expected ErrInvalidQueryPattern for nil storage, got %v", err)
	}
	cancelCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := engine.Execute(cancelCtx, plan, store); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled from Execute, got %v", err)
	}
	if _, err := planner.Plan(cancelCtx, &graph.QueryAST{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled from Plan, got %v", err)
	}
}

func TestMemoryOntologyBridge_NotFoundNilProviderAndCancelledCtx(t *testing.T) {
	nilBridge := graph.NewBridge(nil)
	if _, _, err := nilBridge.Traverse(context.Background(), "A", 1); !errors.Is(err, graph.ErrNodeNotFound) {
		t.Fatalf("expected ErrNodeNotFound for nil provider Traverse, got %v", err)
	}
	if _, err := nilBridge.GetRelated(context.Background(), "A", "REL"); !errors.Is(err, graph.ErrNodeNotFound) {
		t.Fatalf("expected ErrNodeNotFound for nil provider GetRelated, got %v", err)
	}

	emptyProvider := &mockGraphProvider{nodes: map[string]graph.Node{}, edges: map[string][]graph.Edge{}}
	bridge := graph.NewBridge(emptyProvider)
	if _, _, err := bridge.Traverse(context.Background(), "MISSING", 1); !errors.Is(err, graph.ErrNodeNotFound) {
		t.Fatalf("expected ErrNodeNotFound for missing start node, got %v", err)
	}

	cancelCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, err := bridge.Traverse(cancelCtx, "A", 1); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled from Traverse, got %v", err)
	}
	if _, err := bridge.GetRelated(cancelCtx, "A", "REL"); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled from GetRelated, got %v", err)
	}
}
