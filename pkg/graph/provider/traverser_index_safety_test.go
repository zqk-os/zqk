package provider

import (
	"context"
	"slices"
	"testing"
	"time"
)

func TestBoundEdgeTraverser_RemoveNodeCleansDanglingEdgesAndEmptyMaps(t *testing.T) {
	tr := NewBoundEdgeTraverser(nil, 10, time.Second)
	tr.IndexNode(&Node{ID: "a", Labels: []string{"Item"}})
	tr.IndexNode(&Node{ID: "b", Labels: []string{"Item"}})
	tr.IndexNode(&Node{ID: "c", Labels: []string{"Item"}})
	tr.IndexEdge(&Edge{FromID: "a", ToID: "b", Type: "LINKS"})
	tr.IndexEdge(&Edge{FromID: "b", ToID: "c", Type: "LINKS"})

	// Removing node "b" must also remove a->b from a's outEdges and b->c from c's inEdges.
	tr.RemoveNode("b")

	resOut, err := tr.Traverse1Hop(context.Background(), TraversalQuery{
		StartNodeID: "a",
		Direction:   DirectionOutgoing,
	})
	if err != nil {
		t.Fatalf("Traverse1Hop outgoing failed: %v", err)
	}
	if len(resOut.Edges) != 0 || len(resOut.Nodes) != 0 {
		t.Fatalf("expected 0 dangling outgoing edges from a after removing b, got edges=%d nodes=%d", len(resOut.Edges), len(resOut.Nodes))
	}

	resIn, err := tr.Traverse1Hop(context.Background(), TraversalQuery{
		StartNodeID: "c",
		Direction:   DirectionIncoming,
	})
	if err != nil {
		t.Fatalf("Traverse1Hop incoming failed: %v", err)
	}
	if len(resIn.Edges) != 0 || len(resIn.Nodes) != 0 {
		t.Fatalf("expected 0 dangling incoming edges to c after removing b, got edges=%d nodes=%d", len(resIn.Edges), len(resIn.Nodes))
	}

	if len(tr.outEdges) != 0 || len(tr.inEdges) != 0 {
		t.Fatalf("expected empty adjacency maps after cleanup, got out=%d in=%d", len(tr.outEdges), len(tr.inEdges))
	}
}

func TestBoundEdgeTraverser_PropertyFilterMissingTargetAndCypherLimits(t *testing.T) {
	tr := NewBoundEdgeTraverser(nil, 2, time.Second)
	tr.IndexNode(&Node{ID: "src", Labels: []string{"Source"}})
	tr.IndexNode(&Node{ID: "n1", Labels: []string{"Target"}, Properties: map[string]any{"env": "prod"}})
	tr.IndexNode(&Node{ID: "n2", Labels: []string{"Target"}, Properties: map[string]any{"env": "prod"}})
	tr.IndexNode(&Node{ID: "n3", Labels: []string{"Target"}, Properties: map[string]any{"env": "prod"}})
	tr.IndexEdge(&Edge{FromID: "src", ToID: "n1", Type: "CALLS"})
	tr.IndexEdge(&Edge{FromID: "src", ToID: "n2", Type: "CALLS"})
	tr.IndexEdge(&Edge{FromID: "src", ToID: "n3", Type: "CALLS"})
	// Edge to an unindexed node must NOT bypass property filter.
	tr.IndexEdge(&Edge{FromID: "src", ToID: "ghost", Type: "GHOST"})

	ghostQuery := TraversalQuery{
		StartNodeID:  "src",
		Relationship: "GHOST",
		Direction:    DirectionOutgoing,
	}
	ghostQuery.Filter.Properties = map[string]any{"env": "prod"}
	ghostRes, err := tr.Traverse1Hop(context.Background(), ghostQuery)
	if err != nil {
		t.Fatalf("Traverse1Hop ghost failed: %v", err)
	}
	if len(ghostRes.Edges) != 0 {
		t.Fatalf("expected unindexed target to fail property filter, got %d edges", len(ghostRes.Edges))
	}

	// Overflowing LIMIT in Pattern 1 must clamp cleanly to defaultBound (2) instead of wrapping around.
	res1, err := tr.ExecuteCypherSubset(context.Background(), "MATCH (n:Target) RETURN n LIMIT 99999999999999999999999999", nil)
	if err != nil {
		t.Fatalf("ExecuteCypherSubset Pattern 1 failed: %v", err)
	}
	if len(res1.Nodes) != 2 {
		t.Fatalf("expected overflow LIMIT to clamp to defaultBound=2, got %d", len(res1.Nodes))
	}

	// Pattern 2 must honor LIMIT 1.
	res2, err := tr.ExecuteCypherSubset(context.Background(), "MATCH (a:Source)-[r:CALLS]->(b:Target) WHERE a.id = $id RETURN b LIMIT 1", map[string]any{"id": "src"})
	if err != nil {
		t.Fatalf("ExecuteCypherSubset Pattern 2 failed: %v", err)
	}
	if len(res2.Nodes) != 1 {
		t.Fatalf("expected Pattern 2 LIMIT 1 to return 1 node, got %d", len(res2.Nodes))
	}
}

func TestVertexLabelIndex_DeterministicOrderAndNilGuards(t *testing.T) {
	var nilIdx *VertexLabelIndex
	nilIdx.IndexNode(&Node{ID: "x", Labels: []string{"A"}})
	nilIdx.RemoveNode("x")
	if nilIdx.NodeCountForLabel("A") != 0 || nilIdx.TotalIndexedNodes() != 0 || nilIdx.FullScanCount() != 0 {
		t.Fatal("expected zero counts from nil VertexLabelIndex")
	}
	if _, _, f := nilIdx.Stats(); f != 0 {
		t.Fatal("expected zero stats from nil VertexLabelIndex")
	}
	if _, err := nilIdx.LookupByLabel(context.Background(), "A", 10); err == nil {
		t.Fatal("expected error from nil VertexLabelIndex.LookupByLabel")
	}

	var nilTr *BoundEdgeTraverser
	nilTr.IndexNode(&Node{ID: "x"})
	nilTr.RemoveNode("x")
	nilTr.IndexEdge(&Edge{FromID: "a", ToID: "b"})
	nilTr.RemoveEdge("a", "b", "R")
	if _, f := nilTr.Stats(); f != 0 || nilTr.FullScanCount() != 0 {
		t.Fatal("expected zero stats from nil BoundEdgeTraverser")
	}
	if _, err := nilTr.Traverse1Hop(context.Background(), TraversalQuery{StartNodeID: "a"}); err == nil {
		t.Fatal("expected error from nil BoundEdgeTraverser.Traverse1Hop")
	}
	if _, err := nilTr.ExecuteCypherSubset(context.Background(), "MATCH (n:A) RETURN n", nil); err == nil {
		t.Fatal("expected error from nil BoundEdgeTraverser.ExecuteCypherSubset")
	}

	idx := NewVertexLabelIndex()
	if _, err := idx.LookupByLabel(nilContext, "A", 10); err == nil {
		t.Fatal("expected error for nil ctx in LookupByLabel")
	}
	tr := NewBoundEdgeTraverser(idx, 10, time.Second)
	if _, err := tr.Traverse1Hop(nilContext, TraversalQuery{StartNodeID: "a"}); err == nil {
		t.Fatal("expected error for nil ctx in Traverse1Hop")
	}
	if _, err := tr.ExecuteCypherSubset(nilContext, "MATCH (n:A) RETURN n", nil); err == nil {
		t.Fatal("expected error for nil ctx in ExecuteCypherSubset")
	}

	idx.IndexNode(&Node{ID: "n3", Labels: []string{"Zebra", "Alpha"}})
	idx.IndexNode(&Node{ID: "n1", Labels: []string{"Alpha", "Middle"}})
	idx.IndexNode(&Node{ID: "n2", Labels: []string{"Alpha"}})

	labels := idx.IndexedLabels()
	if !slices.Equal(labels, []string{"Alpha", "Middle", "Zebra"}) {
		t.Fatalf("expected sorted IndexedLabels, got %v", labels)
	}

	nodes, err := idx.LookupByLabel(context.Background(), "Alpha", 2)
	if err != nil {
		t.Fatalf("LookupByLabel failed: %v", err)
	}
	if len(nodes) != 2 || nodes[0].ID != "n1" || nodes[1].ID != "n2" {
		t.Fatalf("expected deterministic sorted nodes [n1 n2], got %+v", nodes)
	}
}
