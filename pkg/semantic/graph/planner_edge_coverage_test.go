package graph

import (
	"context"
	"errors"
	"testing"
)

func TestNewTraversalEngine_Defaults(t *testing.T) {
	t.Parallel()
	eng := NewTraversalEngine(TraversalOptions{})
	if eng.opts.MaxDepth != 16 {
		t.Fatalf("expected default MaxDepth=16, got %d", eng.opts.MaxDepth)
	}
	if eng.opts.CyclePolicy != CyclePolicyFailClosed {
		t.Fatalf("expected default CyclePolicy=%q, got %q", CyclePolicyFailClosed, eng.opts.CyclePolicy)
	}
}

func TestMatchPredicates_DottedEqualNotEqualAndMissing(t *testing.T) {
	t.Parallel()
	node := map[string]any{
		"id":     "N-1",
		"kind":   "requirement",
		"status": "active",
	}

	if !matchPredicates(node, []Predicate{
		{Field: "req.status", Operator: "=", Value: "active"},
		{Field: "kind", Operator: "!=", Value: "goal"},
	}) {
		t.Fatalf("expected predicates to match")
	}

	if matchPredicates(node, []Predicate{{Field: "missing_key", Operator: "=", Value: "x"}}) {
		t.Fatalf("expected missing field to return false")
	}
	if matchPredicates(node, []Predicate{{Field: "status", Operator: "=", Value: "draft"}}) {
		t.Fatalf("expected = mismatch to return false")
	}
	if matchPredicates(node, []Predicate{{Field: "status", Operator: "!=", Value: "active"}}) {
		t.Fatalf("expected != match to return false")
	}
}

func TestTraversalEngine_ExecuteAndTraverseStep_EdgePaths(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	store := NewIndexedGraphStorage()
	store.AddNode("A", "goal", map[string]any{"status": "active"})
	store.AddNode("B", "requirement", map[string]any{"status": "active"})
	store.AddNode("C", "requirement", map[string]any{"status": "draft"})
	store.AddNode("D", "criteria", map[string]any{"status": "active"})
	store.AddEdge("A", "contains", "B")
	store.AddEdge("A", "contains", "C")
	store.AddEdge("A", "contains", "D")
	store.AddEdge("A", "contains", "GHOST")
	store.AddEdge("B", "contains", "A") // cycle back to A

	eng := NewTraversalEngine(TraversalOptions{MaxDepth: 4, CyclePolicy: CyclePolicyFailClosed})

	t.Run("nil plan or nil root returns ErrInvalidQueryPattern", func(t *testing.T) {
		if _, err := eng.Execute(ctx, nil, store); !errors.Is(err, ErrInvalidQueryPattern) {
			t.Fatalf("expected ErrInvalidQueryPattern for nil plan, got %v", err)
		}
		if _, err := eng.Execute(ctx, &PhysicalPlan{}, store); !errors.Is(err, ErrInvalidQueryPattern) {
			t.Fatalf("expected ErrInvalidQueryPattern for nil root, got %v", err)
		}
	})

	t.Run("OpIndexSeek missing node, kind mismatch, and filter mismatch return empty", func(t *testing.T) {
		for _, op := range []*PhysicalOperator{
			{Type: OpIndexSeek, TargetID: "NOPE"},
			{Type: OpIndexSeek, TargetID: "A", TargetKind: "requirement"},
			{Type: OpIndexSeek, TargetID: "A", TargetKind: "goal", Filter: []Predicate{{Field: "status", Operator: "=", Value: "archived"}}},
		} {
			res, err := eng.Execute(ctx, &PhysicalPlan{Root: op}, store)
			if err != nil || res.TotalMatched != 0 {
				t.Fatalf("expected 0 matches without error, got res=%+v err=%v", res, err)
			}
		}
	})

	t.Run("unsupported root operator returns ErrUnsupportedOperator", func(t *testing.T) {
		_, err := eng.Execute(ctx, &PhysicalPlan{Root: &PhysicalOperator{Type: OpProject}}, store)
		if !errors.Is(err, ErrUnsupportedOperator) {
			t.Fatalf("expected ErrUnsupportedOperator, got %v", err)
		}
	})

	t.Run("OpFullScan with OpFilter step and OpTraverseEdge filtering", func(t *testing.T) {
		plan := &PhysicalPlan{
			Root: &PhysicalOperator{
				Type:       OpFullScan,
				TargetKind: "goal",
				Filter:     []Predicate{{Field: "status", Operator: "=", Value: "active"}},
				Next: &PhysicalOperator{
					Type:   OpFilter,
					Filter: []Predicate{{Field: "id", Operator: "=", Value: "A"}},
					Next: &PhysicalOperator{
						Type:       OpTraverseEdge,
						Relation:   "contains",
						TargetKind: "requirement",
						Filter:     []Predicate{{Field: "status", Operator: "=", Value: "active"}},
						Next:       &PhysicalOperator{Type: OpProject},
					},
				},
			},
		}
		res, err := eng.Execute(ctx, plan, store)
		if err != nil {
			t.Fatalf("Execute failed: %v", err)
		}
		if res.TotalMatched != 1 || len(res.MatchedPaths[0]) != 2 || res.MatchedPaths[0][1]["id"] != "B" {
			t.Fatalf("expected single path [A, B], got %+v", res.MatchedPaths)
		}
	})

	t.Run("OpFilter step mismatch prunes path", func(t *testing.T) {
		plan := &PhysicalPlan{
			Root: &PhysicalOperator{
				Type:     OpIndexSeek,
				TargetID: "A",
				Next: &PhysicalOperator{
					Type:   OpFilter,
					Filter: []Predicate{{Field: "status", Operator: "=", Value: "closed"}},
				},
			},
		}
		res, err := eng.Execute(ctx, plan, store)
		if err != nil || res.TotalMatched != 0 {
			t.Fatalf("expected pruned empty result, got res=%+v err=%v", res, err)
		}
	})

	t.Run("unsupported step operator returns ErrUnsupportedOperator", func(t *testing.T) {
		plan := &PhysicalPlan{
			Root: &PhysicalOperator{
				Type:     OpIndexSeek,
				TargetID: "A",
				Next:     &PhysicalOperator{Type: OpFullScan},
			},
		}
		if _, err := eng.Execute(ctx, plan, store); !errors.Is(err, ErrUnsupportedOperator) {
			t.Fatalf("expected ErrUnsupportedOperator, got %v", err)
		}
	})

	t.Run("CyclePolicyDeduplicate skips cycle edge without error", func(t *testing.T) {
		dedupEng := NewTraversalEngine(TraversalOptions{MaxDepth: 4, CyclePolicy: CyclePolicyDeduplicate})
		plan := &PhysicalPlan{
			Root: &PhysicalOperator{
				Type:     OpIndexSeek,
				TargetID: "A",
				Next: &PhysicalOperator{
					Type:     OpTraverseEdge,
					Relation: "contains",
					Next: &PhysicalOperator{
						Type:     OpTraverseEdge,
						Relation: "contains",
					},
				},
			},
		}
		res, err := dedupEng.Execute(ctx, plan, store)
		if err != nil {
			t.Fatalf("expected dedup cycle policy to skip without error, got %v", err)
		}
		if res.TotalMatched != 0 {
			t.Fatalf("expected 0 completed 2-hop paths after skipping cycle, got %d", res.TotalMatched)
		}
	})
}
