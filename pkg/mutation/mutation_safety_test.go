package mutation

import (
	"context"
	"testing"
)

// nilContext is a nil context for calls that intentionally pass or clear a nil context.
var nilContext context.Context

func TestMutation_DeepCopyNilGuardsAndNilApplier(t *testing.T) {
	// Nil ZQLExecutor guards
	var nilExec *ZQLExecutor
	if nilExec.WithObjectResolver(nil) != nil || nilExec.Engine() != nil {
		t.Fatal("expected nil returns from nil ZQLExecutor")
	}
	if _, err := nilExec.Execute(context.Background(), &ZQLProgram{}); err == nil {
		t.Fatal("expected error for nil ZQLExecutor.Execute")
	}

	// Nil ctx in Execute must not panic
	exec := NewZQLExecutor(nil)
	if _, err := exec.Execute(nilContext, &ZQLProgram{
		Statements: []Statement{{NodeType: StmtRollbackTransaction}},
	}); err != nil {
		t.Fatalf("Execute with nil ctx on rollback program: %v", err)
	}

	// Nil TransactionEngine guards
	var nilEng *TransactionEngine
	if _, ok := nilEng.Get(context.Background(), "x"); ok {
		t.Fatal("expected false from nil TransactionEngine.Get")
	}
	if nilEng.Count(context.Background()) != 0 {
		t.Fatal("expected 0 from nil TransactionEngine.Count")
	}
	nilEng.Seed("x", map[string]any{"a": 1}) // must not panic
	if err := nilEng.ExecuteTransaction(context.Background(), NewTransaction("t", IsolationAllOrNothing)); err == nil {
		t.Fatal("expected error for nil TransactionEngine.ExecuteTransaction")
	}

	eng := NewTransactionEngine()
	if err := eng.ExecuteTransaction(context.Background(), nil); err == nil {
		t.Fatal("expected error for nil Transaction")
	}

	// Deep copy isolation in Seed & Get
	orig := map[string]any{
		"nested": map[string]any{"k": "v1"},
		"tags":   []string{"a", "b"},
		"items":  []any{"x", map[string]any{"inner": "y"}},
	}
	eng.Seed("OBJ-1", orig)
	orig["nested"].(map[string]any)["k"] = "mutated-orig"
	orig["tags"].([]string)[0] = "mutated-orig"

	got, ok := eng.Get(context.Background(), "OBJ-1")
	if !ok {
		t.Fatal("expected OBJ-1 in store")
	}
	if got["nested"].(map[string]any)["k"] != "v1" {
		t.Fatalf("Seed did not deep-copy nested map: got %v", got["nested"])
	}
	if got["tags"].([]string)[0] != "a" {
		t.Fatalf("Seed did not deep-copy []string: got %v", got["tags"])
	}

	// Mutating the returned copy from Get must not affect stored state
	got["nested"].(map[string]any)["k"] = "mutated-get"
	got["tags"].([]string)[0] = "mutated-get"
	got2, _ := eng.Get(context.Background(), "OBJ-1")
	if got2["nested"].(map[string]any)["k"] != "v1" || got2["tags"].([]string)[0] != "a" {
		t.Fatalf("Get did not deep-copy stored value: got %+v", got2)
	}

	// Nil applier in Transaction.Commit must return error instead of panicking
	tx := NewTransaction("tx-nil-applier", IsolationAllOrNothing)
	if err := tx.Begin(); err != nil {
		t.Fatalf("Begin: %v", err)
	}
	if err := tx.Stage(Mutation{Action: ActionCreateNode, TargetKind: "goal", TargetID: "GOAL-1"}); err != nil {
		t.Fatalf("Stage: %v", err)
	}
	if err := tx.PreCheck(context.Background(), func(context.Context, int, *Mutation) error { return nil }); err != nil {
		t.Fatalf("PreCheck: %v", err)
	}
	if err := tx.Commit(context.Background(), nil); err == nil {
		t.Fatal("expected error for nil applier in Transaction.Commit")
	}
}
