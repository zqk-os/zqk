package main

import (
	"bytes"
	"go/format"
	"go/parser"
	"go/token"
	"strings"
	"testing"
)

func TestInspectPaths_AutoFixPreservesJoinArgumentOrder(t *testing.T) {
	t.Parallel()

	src := `package sample

import "path/filepath"

func target(root string) string {
	return filepath.Join(root, ".zqk/custom_dir", "child.yaml")
}
`
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "sample.go", src, parser.ParseComments)
	if err != nil {
		t.Fatalf("ParseFile: %v", err)
	}
	violations, modified := inspectPaths(fset, f, "sample.go", true, "github.com/zqk-os/zqk/pkg/paths")
	if !modified || len(violations) == 0 {
		t.Fatalf("expected violation and modification, got modified=%v violations=%d", modified, len(violations))
	}
	var buf bytes.Buffer
	if err := format.Node(&buf, fset, f); err != nil {
		t.Fatalf("format.Node: %v", err)
	}
	got := buf.String()
	want := `filepath.Join(root, paths.ProjectDataDir, "custom_dir", "child.yaml")`
	if !strings.Contains(got, want) {
		t.Fatalf("argument order corrupted:\ngot:\n%s\nwant substring:\n%s", got, want)
	}
}

func TestInspectDuplicateStrings_DeterministicOrder(t *testing.T) {
	t.Parallel()

	src := `package sample

func demo() (string, string, string, string) {
	a := "repeated_first"
	b := "repeated_second"
	c := "repeated_first"
	d := "repeated_second"
	return a, b, c, d
}
`
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "sample.go", src, parser.ParseComments)
	if err != nil {
		t.Fatalf("ParseFile: %v", err)
	}
	v1 := inspectDuplicateStrings(fset, f, "sample.go")
	if len(v1) != 2 {
		t.Fatalf("expected 2 duplicate violations, got %d", len(v1))
	}
	if v1[0].Pos.Line >= v1[1].Pos.Line {
		t.Fatalf("expected violations sorted by line, got %d then %d", v1[0].Pos.Line, v1[1].Pos.Line)
	}
	for i := 0; i < 10; i++ {
		v2 := inspectDuplicateStrings(fset, f, "sample.go")
		if v2[0].Message != v1[0].Message || v2[1].Message != v1[1].Message {
			t.Fatalf("nondeterministic duplicate violation order: %+v vs %+v", v1, v2)
		}
	}
}
