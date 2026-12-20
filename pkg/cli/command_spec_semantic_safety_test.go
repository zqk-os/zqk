package cli

import (
	"context"
	"testing"
)

func TestSemanticTraverser_DeterministicParseQuery(t *testing.T) {
	st := NewSemanticTraverser(nil)
	for i := 0; i < 50; i++ {
		parsed := st.parseQuery("find commands to delete tasks")
		if parsed.OperationType != "delete" {
			t.Fatalf("iteration %d: got OperationType %q, want %q", i, parsed.OperationType, "delete")
		}
	}
}

func TestSemanticTraverser_NilSafety(t *testing.T) {
	var nilST *SemanticTraverser
	if nilST.WithAliasRegistry(nil) != nil {
		t.Fatal("expected nil WithAliasRegistry on nil receiver")
	}
	if _, err := nilST.FindCommands(context.Background(), "list tasks"); err == nil {
		t.Fatal("expected error from nil FindCommands")
	}
	if _, err := nilST.TraverseCommands(context.Background()).For("tasks").WithOperation("list").WithName("x").Execute(); err == nil {
		t.Fatal("expected error from nil-conn Execute")
	}

	st := NewSemanticTraverser(nil).WithAliasRegistry(nil)
	resolved := st.resolveSemantics(&SemanticQuery{TargetKindHint: "tasks", OperationType: "list"})
	if len(resolved.TargetKinds) != 1 || resolved.TargetKinds[0] != "tasks" {
		t.Fatalf("expected direct fallback when aliasRegistry is nil, got %#v", resolved.TargetKinds)
	}
}

func TestCommandTraversal_ChainedForNoParamCollision(t *testing.T) {
	ct := NewCommandTraversal(nilContext, nil, nil).For("goal").For("requirement")
	q := ct.buildQuery()
	if q.Params["targetKind0"] != "goal" || q.Params["targetKind1"] != "requirement" {
		t.Fatalf("expected distinct targetKind0/targetKind1 params, got %#v", q.Params)
	}
}
