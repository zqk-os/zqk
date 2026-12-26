package graph

import (
	"context"
	"errors"
	"testing"

	"github.com/zqk-os/zqk/pkg/ontology"
)

type countingCancelContext struct {
	context.Context
	remaining int
}

func (c *countingCancelContext) Err() error {
	if c.remaining > 0 {
		c.remaining--
		return nil
	}
	return context.Canceled
}

type hookGraphProvider struct {
	nodes         map[string]Node
	edges         map[string][]Edge
	edgeErr       map[string]error
	onGetNode     func(id string)
	onGetOutbound func(sourceID string)
}

func (p *hookGraphProvider) GetNode(_ context.Context, id string) (Node, error) {
	if p.onGetNode != nil {
		p.onGetNode(id)
	}
	n, ok := p.nodes[id]
	if !ok {
		return Node{}, ErrNodeNotFound
	}
	return n, nil
}

func (p *hookGraphProvider) GetOutboundEdges(_ context.Context, sourceID string) ([]Edge, error) {
	if p.onGetOutbound != nil {
		p.onGetOutbound(sourceID)
	}
	if err, ok := p.edgeErr[sourceID]; ok {
		return nil, err
	}
	return p.edges[sourceID], nil
}

func TestDefaultBridge_BoundaryAndCancellation(t *testing.T) {
	t.Parallel()

	t.Run("nil receiver returns ErrNodeNotFound", func(t *testing.T) {
		t.Parallel()
		var nilBridge *defaultBridge
		if _, _, err := nilBridge.Traverse(context.Background(), "A", 1); !errors.Is(err, ErrNodeNotFound) {
			t.Fatalf("expected ErrNodeNotFound for nil Traverse, got %v", err)
		}
		if _, err := nilBridge.GetRelated(context.Background(), "A", "rel"); !errors.Is(err, ErrNodeNotFound) {
			t.Fatalf("expected ErrNodeNotFound for nil GetRelated, got %v", err)
		}
	})

	t.Run("negative maxDepth returns ErrMaxDepthExceeded", func(t *testing.T) {
		t.Parallel()
		bridge := NewBridge(&hookGraphProvider{})
		if _, _, err := bridge.Traverse(context.Background(), "A", -1); !errors.Is(err, ErrMaxDepthExceeded) {
			t.Fatalf("expected ErrMaxDepthExceeded, got %v", err)
		}
	})

	t.Run("diamond graph skips duplicate queued node", func(t *testing.T) {
		t.Parallel()
		provider := &hookGraphProvider{
			nodes: map[string]Node{
				"A": {ID: "A", Class: ontology.Class{Name: "Alpha"}},
				"B": {ID: "B", Class: ontology.Class{Name: "Beta"}},
				"C": {ID: "C", Class: ontology.Class{Name: "Gamma"}},
				"D": {ID: "D", Class: ontology.Class{Name: "Delta"}},
			},
			edges: map[string][]Edge{
				"A": {
					{SourceID: "A", TargetID: "B", Relation: "links"},
					{SourceID: "A", TargetID: "C", Relation: "links"},
				},
				"B": {{SourceID: "B", TargetID: "D", Relation: "links"}},
				"C": {{SourceID: "C", TargetID: "D", Relation: "links"}},
			},
			edgeErr: map[string]error{
				"D": errors.New("edge lookup failed"),
			},
		}

		nodes, edges, err := NewBridge(provider).Traverse(context.Background(), "A", 2)
		if err != nil {
			t.Fatalf("unexpected Traverse error: %v", err)
		}
		if len(nodes) != 4 {
			t.Fatalf("expected 4 unique nodes, got %d", len(nodes))
		}
		if len(edges) != 4 {
			t.Fatalf("expected 4 edges, got %d", len(edges))
		}
	})

	t.Run("Traverse returns context error mid-loop", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithCancel(context.Background())
		provider := &hookGraphProvider{
			nodes: map[string]Node{
				"A": {ID: "A"},
				"B": {ID: "B"},
			},
			edges: map[string][]Edge{
				"A": {{SourceID: "A", TargetID: "B", Relation: "links"}},
			},
			onGetOutbound: func(sourceID string) {
				if sourceID == "A" {
					cancel()
				}
			},
		}

		if _, _, err := NewBridge(provider).Traverse(ctx, "A", 2); !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled mid-traversal, got %v", err)
		}
	})

	t.Run("GetRelated propagates edge error and mid-loop cancellation", func(t *testing.T) {
		t.Parallel()
		expectedErr := errors.New("storage unavailable")
		errProvider := &hookGraphProvider{
			edgeErr: map[string]error{"A": expectedErr},
		}
		if _, err := NewBridge(errProvider).GetRelated(context.Background(), "A", "links"); !errors.Is(err, expectedErr) {
			t.Fatalf("expected %v, got %v", expectedErr, err)
		}

		ctx, cancel := context.WithCancel(context.Background())
		cancelProvider := &hookGraphProvider{
			nodes: map[string]Node{
				"B": {ID: "B"},
				"C": {ID: "C"},
			},
			edges: map[string][]Edge{
				"A": {
					{SourceID: "A", TargetID: "B", Relation: "links"},
					{SourceID: "A", TargetID: "C", Relation: "links"},
				},
			},
			onGetNode: func(id string) {
				if id == "B" {
					cancel()
				}
			},
		}
		if _, err := NewBridge(cancelProvider).GetRelated(ctx, "A", "links"); !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled in GetRelated loop, got %v", err)
		}
	})
}

func TestQueryPlanner_BoundaryPredicatesAndNilQuery(t *testing.T) {
	t.Parallel()

	planner := NewQueryPlanner()
	ctx := context.Background()

	t.Run("nil query returns ErrInvalidQueryPattern", func(t *testing.T) {
		t.Parallel()
		if _, err := planner.Plan(ctx, nil); !errors.Is(err, ErrInvalidQueryPattern) {
			t.Fatalf("expected ErrInvalidQueryPattern, got %v", err)
		}
	})

	t.Run("id anchor extraction and residual predicate filter operator", func(t *testing.T) {
		t.Parallel()
		ast := &QueryAST{
			StartNode: NodePattern{
				Variable: "s",
				Kind:     "item",
			},
			Steps: []TraversalStep{
				{
					Edge: EdgePattern{Relation: "links", Direction: "outgoing"},
					Node: NodePattern{Variable: "t", Kind: "item"},
				},
			},
			Where: []Predicate{
				{Field: "id", Operator: "=", Value: "ANCHOR-1"},
				{Field: "s.id", Operator: "=", Value: "ANCHOR-2"},
				{Field: "kind", Operator: "=", Value: "item"},
				{Field: "t.status", Operator: "=", Value: "open"},
				{Field: "unmatched.priority", Operator: "=", Value: "high"},
			},
		}

		plan, err := planner.Plan(ctx, ast)
		if err != nil {
			t.Fatalf("Plan failed: %v", err)
		}
		if plan.Strategy != "index_accelerated" || !plan.PushdownDone {
			t.Fatalf("expected index_accelerated with pushdown, got strategy=%q pushdown=%v", plan.Strategy, plan.PushdownDone)
		}
		if plan.Root.Type != OpIndexSeek || plan.Root.TargetID != "ANCHOR-2" {
			t.Fatalf("expected OpIndexSeek ANCHOR-2, got %+v", plan.Root)
		}
		stepOp := plan.Root.Next
		if stepOp == nil || stepOp.Type != OpTraverseEdge || len(stepOp.Filter) != 1 {
			t.Fatalf("expected OpTraverseEdge with 1 pushed predicate, got %+v", stepOp)
		}
		filterOp := stepOp.Next
		if filterOp == nil || filterOp.Type != OpFilter || len(filterOp.Filter) != 1 || filterOp.Filter[0].Field != "unmatched.priority" {
			t.Fatalf("expected residual OpFilter for unmatched.priority, got %+v", filterOp)
		}
		if filterOp.Next == nil || filterOp.Next.Type != OpProject {
			t.Fatalf("expected terminal OpProject, got %+v", filterOp.Next)
		}
	})
}

func TestIndexedGraphStorage_NilReceiverGuards(t *testing.T) {
	t.Parallel()

	var nilStore *IndexedGraphStorage
	nilStore.AddNode("n1", "item", map[string]any{"k": "v"})
	nilStore.AddEdge("n1", "rel", "n2")
	if node, ok := nilStore.GetNode("n1"); ok || node != nil {
		t.Fatalf("expected (nil, false) for nil GetNode, got (%v, %v)", node, ok)
	}
	if edges := nilStore.GetOutboundEdges("n1", "rel"); edges != nil {
		t.Fatalf("expected nil edges for nil GetOutboundEdges, got %v", edges)
	}
	if total := nilStore.TotalNodes(); total != 0 {
		t.Fatalf("expected 0 TotalNodes for nil store, got %d", total)
	}
	nilStore.ResetMetrics()
	if nodes, edges := nilStore.Metrics(); nodes != 0 || edges != 0 {
		t.Fatalf("expected (0, 0) Metrics for nil store, got (%d, %d)", nodes, edges)
	}
}

func TestTraversalEngine_CancellationAndNilActivePathIDs(t *testing.T) {
	t.Parallel()

	store := NewIndexedGraphStorage()
	store.AddNode("A", "item", map[string]any{"status": "open"})
	store.AddNode("B", "item", map[string]any{"status": "open"})
	store.AddEdge("A", "next", "B")

	eng := NewTraversalEngine(DefaultTraversalOptions())
	fullScanPlan := &PhysicalPlan{
		Root: &PhysicalOperator{
			Type: OpFullScan,
			Next: &PhysicalOperator{Type: OpProject},
		},
	}

	t.Run("nil engine returns ErrInvalidQueryPattern", func(t *testing.T) {
		t.Parallel()
		var nilEng *TraversalEngine
		if _, err := nilEng.Execute(context.Background(), fullScanPlan, store); !errors.Is(err, ErrInvalidQueryPattern) {
			t.Fatalf("expected ErrInvalidQueryPattern, got %v", err)
		}
	})

	t.Run("context cancellation during candidate loop", func(t *testing.T) {
		t.Parallel()
		ctx := &countingCancelContext{Context: context.Background(), remaining: 1}
		if _, err := eng.Execute(ctx, fullScanPlan, store); !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled in candidate loop, got %v", err)
		}
	})

	t.Run("context cancellation inside traverseStep", func(t *testing.T) {
		t.Parallel()
		ctx := &countingCancelContext{Context: context.Background(), remaining: 2}
		if _, err := eng.Execute(ctx, fullScanPlan, store); !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled in traverseStep, got %v", err)
		}
	})

	t.Run("traverseStep initializes nil activePathIDs map", func(t *testing.T) {
		t.Parallel()
		startNode, ok := store.GetNode("A")
		if !ok {
			t.Fatal("expected node A")
		}
		op := &PhysicalOperator{
			Type:     OpTraverseEdge,
			Relation: "next",
			Next:     &PhysicalOperator{Type: OpProject},
		}
		paths, err := eng.traverseStep(context.Background(), op, []map[string]any{startNode}, nil, 1, store)
		if err != nil {
			t.Fatalf("unexpected traverseStep error: %v", err)
		}
		if len(paths) != 1 || len(paths[0]) != 2 || paths[0][1]["id"] != "B" {
			t.Fatalf("expected single path [A, B], got %+v", paths)
		}
	})
}
