package mutation

import (
	"context"
	"strings"
	"testing"
)

func TestZQLExecutor_EdgeAndErrorPaths(t *testing.T) {
	ctx := context.Background()
	exec := NewZQLExecutor(NewTransactionEngine())

	// 1. nil program
	if _, err := exec.Execute(ctx, nil); err == nil {
		t.Fatal("expected error for nil ZQLProgram")
	}

	// 2. Cancelled context triggers rollback
	cancelledCtx, cancel := context.WithCancel(ctx)
	cancel()
	prog, err := ParseZQL(`BEGIN TRANSACTION; UPSERT goal { id: "GOAL-1", title: "T", status: "originated" }; COMMIT TRANSACTION;`)
	if err != nil {
		t.Fatalf("ParseZQL: %v", err)
	}
	if _, err := exec.Execute(cancelledCtx, prog); err == nil {
		t.Fatal("expected error for cancelled context")
	}

	// 3. Explicit ROLLBACK TRANSACTION statement
	rbProg, err := ParseZQL(`BEGIN TRANSACTION; UPSERT goal { id: "GOAL-RB", title: "T", status: "originated" }; ROLLBACK TRANSACTION;`)
	if err != nil {
		t.Fatalf("ParseZQL rollback: %v", err)
	}
	rbRec, err := exec.Execute(ctx, rbProg)
	if err != nil {
		t.Fatalf("Execute rollback: %v", err)
	}
	if rbRec.Committed {
		t.Fatal("expected Committed=false after ROLLBACK TRANSACTION")
	}

	// 4. resolveExpression error paths: nil, unbound variable, non-object path, missing field, nested object/list errors
	if val, err := exec.resolveExpression(nil, map[string]any{}); err != nil || val != nil {
		t.Fatalf("resolveExpression(nil) = (%v, %v), want (nil, nil)", val, err)
	}
	if _, err := exec.resolveExpression(VariableRefExpr{VariableName: "missing"}, map[string]any{}); err == nil {
		t.Fatal("expected error for unbound variable")
	}
	if _, err := exec.resolveExpression(
		VariableRefExpr{VariableName: "scalar", Path: []string{"field"}},
		map[string]any{"scalar": "not-a-map"},
	); err == nil {
		t.Fatal("expected error accessing path on non-object")
	}
	if _, err := exec.resolveExpression(
		VariableRefExpr{VariableName: "obj", Path: []string{"nope"}},
		map[string]any{"obj": map[string]any{"id": "1"}},
	); err == nil {
		t.Fatal("expected error for missing field in object")
	}
	if _, err := exec.resolveExpression(
		ObjectLiteralExpr{Fields: map[string]ZQLExpression{"bad": VariableRefExpr{VariableName: "nope"}}},
		map[string]any{},
	); err == nil {
		t.Fatal("expected error propagating from ObjectLiteralExpr")
	}
	if _, err := exec.resolveExpression(
		ListLiteralExpr{Items: []ZQLExpression{VariableRefExpr{VariableName: "nope"}}},
		map[string]any{},
	); err == nil {
		t.Fatal("expected error propagating from ListLiteralExpr")
	}
	if _, err := exec.resolveExpression(
		UpsertExpr{Kind: "goal", ID: VariableRefExpr{VariableName: "nope"}},
		map[string]any{},
	); err == nil {
		t.Fatal("expected error propagating from UpsertExpr.ID")
	}

	// 5. WithObjectResolver consults both in-memory engine and external resolver
	resolverExec := NewZQLExecutor(NewTransactionEngine()).WithObjectResolver(func(_ context.Context, id string) (map[string]any, bool, error) {
		if id == "GOAL-EXT-1" {
			return map[string]any{"id": id, "status": "originated"}, true, nil
		}
		return nil, false, nil
	})
	resolverExec.Engine().Seed("GOAL-MEM-1", map[string]any{"id": "GOAL-MEM-1", "status": "planned"})
	if defVal, ok := resolverExec.validator.(*DefaultPreflightValidator); ok && defVal.statusResolver != nil {
		if st, found := defVal.statusResolver(ctx, "GOAL-MEM-1"); !found || st != "planned" {
			t.Fatalf("expected planned from engine, got (%q, %v)", st, found)
		}
		if st, found := defVal.statusResolver(ctx, "GOAL-EXT-1"); !found || st != "originated" {
			t.Fatalf("expected originated from external resolver, got (%q, %v)", st, found)
		}
		if _, found := defVal.statusResolver(ctx, "GOAL-MISSING"); found {
			t.Fatal("expected found=false for missing object")
		}
	}
}

func TestZQLParser_UpsertReturningAndSyntaxErrors(t *testing.T) {
	// Valid UPSERT with ID, WITH, list literal, and RETURNING list / star
	validPrograms := []string{
		`UPSERT goal ID "GOAL-1" WITH { title: "T", tags: ["a", "b"] } RETURNING id, title;`,
		`UPSERT goal { id: "GOAL-2", title: "T2" } RETURNING *;`,
		`LET $g = UPSERT goal ID "GOAL-3" WITH { title: "T3" } RETURNING id;`,
	}
	for _, src := range validPrograms {
		if _, err := ParseZQL(src); err != nil {
			t.Errorf("ParseZQL(%q) unexpected error: %v", src, err)
		}
	}

	invalidPrograms := []string{
		`UPSERT goal { title: "missing semicolon" }`,
		`UPSERT goal { title: "bad returning" } RETURNING 123;`,
		`UPSERT goal ID ;`,
		`UPSERT goal { title: [1, 2 };`,
		`UPSERT goal { 123: "bad key" };`,
		`LET badvar = "missing dollar";`,
		`BEGIN TRANSACTION ISOLATION LEVEL;`,
	}
	for _, src := range invalidPrograms {
		if _, err := ParseZQL(src); err == nil {
			t.Errorf("ParseZQL(%q) expected syntax error, got nil", src)
		}
	}
}

func TestMutationHelpersAndPreflightNil(t *testing.T) {
	// NormalizeIsolationMode unknown mode falls back to IsolationAllOrNothing
	if got := NormalizeIsolationMode(IsolationMode("unknown_mode")); got != IsolationAllOrNothing {
		t.Fatalf("NormalizeIsolationMode(unknown) = %q, want %q", got, IsolationAllOrNothing)
	}
	if got := NormalizeIsolationMode(IsolationDryRun); got != IsolationDryRun {
		t.Fatalf("NormalizeIsolationMode(dry_run) = %q, want %q", got, IsolationDryRun)
	}
	if got := NormalizeIsolationMode(IsolationPartialCommit); got != IsolationPartialCommit {
		t.Fatalf("NormalizeIsolationMode(partial_commit) = %q, want %q", got, IsolationPartialCommit)
	}

	// FromMap marshal error (unserializable value) and unmarshal error (wrong type)
	if _, err := FromMap(map[string]any{"bad": func() {}}); err == nil {
		t.Fatal("FromMap(func) expected marshal error")
	}
	if _, err := FromMap(map[string]any{"action": 123}); err == nil {
		t.Fatal("FromMap with non-string action expected error")
	}

	// Preflight Validate(nil) returns rejected_failclosed
	v := NewDefaultPreflightValidator()
	rec, err := v.Validate(context.Background(), nil)
	if err != nil {
		t.Fatalf("Validate(nil) unexpected error: %v", err)
	}
	if rec.Valid || !strings.Contains(rec.Disposition, "rejected") {
		t.Fatalf("expected rejected_failclosed receipt for nil mutation, got %+v", rec)
	}

	// AST marker methods (compile + coverage)
	var exprs []ZQLExpression = []ZQLExpression{
		LiteralExpr{},
		VariableRefExpr{},
		ObjectLiteralExpr{},
		ListLiteralExpr{},
		UpsertExpr{},
	}
	for _, e := range exprs {
		e.isZQLExpr()
	}
}
