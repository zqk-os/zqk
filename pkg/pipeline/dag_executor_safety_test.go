package pipeline

import (
	"context"
	"testing"
	"time"
)

func TestDAGExecutor_CycleMissingDepEmptyAndNilGuards(t *testing.T) {
	pool := &mockExecutor{shouldFail: make(map[string]bool)}
	exec := NewDAGExecutor(pool)

	// Nil receiver / nil pool / nil dag must return errors without panicking.
	var nilExec *DAGExecutor
	if err := nilExec.Execute(context.Background(), NewDAG()); err == nil {
		t.Fatalf("expected error from nil DAGExecutor")
	}
	if err := NewDAGExecutor(nil).Execute(context.Background(), NewDAG()); err == nil {
		t.Fatalf("expected error from DAGExecutor with nil pool")
	}
	if err := exec.Execute(context.Background(), nil); err == nil {
		t.Fatalf("expected error from nil DAG")
	}

	// Empty DAG must return cleanly instead of hanging forever.
	ctxEmpty, cancelEmpty := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancelEmpty()
	if err := exec.Execute(ctxEmpty, NewDAG()); err != nil {
		t.Fatalf("expected empty DAG to succeed cleanly, got %v", err)
	}

	// Cyclic DAG must fail fast with deadlock error instead of hanging until timeout.
	cyclic := NewDAG()
	cyclic.AddNode(nil) // nil node ignored safely
	cyclic.AddNode(&Node{ID: "A", Dependencies: []string{"B"}})
	cyclic.AddNode(&Node{ID: "B", Dependencies: []string{"A"}})
	ctxCycle, cancelCycle := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancelCycle()
	if err := exec.Execute(ctxCycle, cyclic); err == nil {
		t.Fatalf("expected deadlock error on cyclic DAG")
	}

	// Unsatisfied missing dependency must fail fast instead of hanging.
	missing := NewDAG()
	missing.AddNode(&Node{ID: "A", Dependencies: []string{"DOES_NOT_EXIST"}})
	ctxMissing, cancelMissing := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancelMissing()
	if err := exec.Execute(ctxMissing, missing); err == nil {
		t.Fatalf("expected deadlock error on missing dependency DAG")
	}
}

func TestDAG_NextReadyDeterministicOrder(t *testing.T) {
	dag := NewDAG()
	for _, id := range []string{"Z", "M", "A", "K", "B"} {
		dag.AddNode(&Node{ID: id})
	}
	ready := dag.NextReady()
	if len(ready) != 5 {
		t.Fatalf("expected 5 ready nodes, got %d", len(ready))
	}
	want := []string{"A", "B", "K", "M", "Z"}
	for i, w := range want {
		if ready[i].ID != w {
			t.Fatalf("expected sorted NextReady %v, got idx %d = %q", want, i, ready[i].ID)
		}
	}
}
