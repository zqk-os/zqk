package convergerollup

import (
	"fmt"
	"testing"

	"github.com/zqk-os/zqk/pkg/objects"
)

func TestValidateNestLink_RejectsChildSubtreeExceedingMaxDepth(t *testing.T) {
	// Coordinator CVS-ROOT (depth 0) -> CVS-P1 (depth 1).
	// Candidate child CVS-C1 already has subtree CVS-C1 -> CVS-C2 -> CVS-C3 (subtree depth 2).
	// Linking CVS-C1 under CVS-P1 with maxDepth=3 would place CVS-C3 at depth 1+1+2 = 4 > 3.
	graph := map[string][]string{
		"CVS-ROOT": {"CVS-P1"},
		"CVS-P1":   nil,
		"CVS-C1":   {"CVS-C2"},
		"CVS-C2":   {"CVS-C3"},
		"CVS-C3":   nil,
	}
	loader := func(id string) ([]string, string, string, error) {
		return graph[id], "active", "c1_scope", nil
	}

	if err := ValidateNestLink("CVS-ROOT", "CVS-P1", "CVS-C1", 3, loader); err == nil {
		t.Fatalf("expected error when child subtree pushes total depth past maxDepth=3")
	}
	if err := ValidateNestLink("CVS-ROOT", "CVS-P1", "CVS-C1", 4, loader); err != nil {
		t.Fatalf("expected link to succeed when maxDepth=4 accommodates subtree, got %v", err)
	}
}

func TestChildSessionFields_ClonesPredictionsAndTrimsParentID(t *testing.T) {
	preds := map[string]any{"latency_ms": 100}
	fields := ChildSessionFields(NestSpawnRequest{
		ParentID:    "  CVS-PARENT  ",
		Title:       "child",
		Predictions: preds,
	})
	preds["latency_ms"] = 999
	preds["injected"] = true

	refs, ok := fields[objects.FieldKeyRelatedObjectRefs].([]string)
	if !ok || len(refs) != 1 || refs[0] != "CVS-PARENT" {
		t.Fatalf("expected trimmed parent ID in related_object_refs, got %v", fields[objects.FieldKeyRelatedObjectRefs])
	}
	gotPreds, ok := fields[objects.FieldKeyPredictions].(map[string]any)
	if !ok || gotPreds["latency_ms"] != 100 {
		t.Fatalf("expected cloned predictions to keep original value 100, got %v", gotPreds)
	}
	if _, leaked := gotPreds["injected"]; leaked {
		t.Fatalf("expected caller mutation not to leak into ChildSessionFields")
	}
}

func TestDetectCVSRefCycle_DiamondDAGPolynomialMemoization(t *testing.T) {
	// Build a 16-layer diamond DAG (2^16 = 65536 paths if unmemoized) with no cycles.
	const layers = 16
	graph := make(map[string][]string, layers*2+2)
	for i := 0; i < layers; i++ {
		left := fmt.Sprintf("CVS-L%d", i)
		right := fmt.Sprintf("CVS-R%d", i)
		nextL := fmt.Sprintf("CVS-L%d", i+1)
		nextR := fmt.Sprintf("CVS-R%d", i+1)
		graph[left] = []string{nextL, nextR}
		graph[right] = []string{nextL, nextR}
	}
	graph["CVS-ROOT"] = []string{"CVS-L0", "CVS-R0"}

	calls := 0
	cyc, found := DetectCVSRefCycle("CVS-ROOT", func(id string) ([]string, error) {
		calls++
		return graph[id], nil
	}, layers+2)
	if found || len(cyc) > 0 {
		t.Fatalf("expected no cycle in diamond DAG, got %v", cyc)
	}
	if calls > 100 {
		t.Fatalf("expected memoized DAG traversal to visit each node once (<=100 calls), got %d", calls)
	}
}
