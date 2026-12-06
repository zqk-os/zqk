package ast

import "testing"

func TestASTInspector_NilZeroAndPointerEmbeddedGuards(t *testing.T) {
	t.Parallel()

	var nilInspector *ASTInspector
	if _, err := nilInspector.ParseSource("a.go", []byte("package a")); err == nil {
		t.Fatal("expected error for nil ASTInspector.ParseSource")
	}
	if _, err := nilInspector.ParseFile("a.go"); err == nil {
		t.Fatal("expected error for nil ASTInspector.ParseFile")
	}
	if got := nilInspector.FindStructNames(nil); got != nil {
		t.Fatalf("expected nil FindStructNames(nil), got %v", got)
	}
	if nilInspector.HasEmbeddedType(nil, "Foo", "BaseObject") {
		t.Fatalf("expected false for nil file")
	}

	// Zero-value inspector with nil Fset must not panic.
	var zeroInspector ASTInspector
	src := []byte("package demo\ntype Sample struct { *dna.BaseObject }\n")
	f, err := zeroInspector.ParseSource("sample.go", src)
	if err != nil {
		t.Fatalf("ParseSource on zero-value inspector failed: %v", err)
	}
	if !zeroInspector.HasEmbeddedType(f, "Sample", "BaseObject") {
		t.Fatalf("expected pointer embedded type *dna.BaseObject to be detected")
	}
}
