package cli

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type stubSpecProcessor struct {
	root string
}

func (s *stubSpecProcessor) ProjectRoot() string               { return s.root }
func (s *stubSpecProcessor) OperationContext() context.Context { return context.Background() }

func TestCommandSpecBuilder_NilGuards(t *testing.T) {
	var nilBuilder *CommandSpecBuilder
	if nilBuilder.WithProcessor(nil) != nil || nilBuilder.WithSpecsDir("/tmp") != nil || nilBuilder.RegisterRunE("fn", nil) != nil {
		t.Fatal("nil CommandSpecBuilder fluent methods should return nil")
	}
	if _, err := nilBuilder.Build(); err == nil {
		t.Fatal("nil CommandSpecBuilder.Build() expected error")
	}
	if _, err := NewCommandSpecBuilder(nil).Build(); err == nil {
		t.Fatal("CommandSpecBuilder with nil spec expected error")
	}

	// Zero-value builder with nil runERegistry
	zero := &CommandSpecBuilder{spec: &CommandSpec{Name: "test", Short: "s", RunE: "fn"}}
	zero.RegisterRunE("fn", func(*cobra.Command, []string) error { return nil })
	if _, err := zero.Build(); err != nil {
		t.Fatalf("zero-value CommandSpecBuilder after RegisterRunE failed: %v", err)
	}

	var nilCRUD *CRUDCommandSpecBuilder
	if nilCRUD.WithProcessor(nil) != nil || nilCRUD.WithSpecsDir("/tmp") != nil || nilCRUD.RegisterRunE("fn", nil) != nil {
		t.Fatal("nil CRUDCommandSpecBuilder fluent methods should return nil")
	}
	if _, err := nilCRUD.Build(); err == nil {
		t.Fatal("nil CRUDCommandSpecBuilder.Build() expected error")
	}
	if _, err := NewCRUDCommandSpecBuilder(nil).Build(); err == nil {
		t.Fatal("CRUDCommandSpecBuilder with nil spec expected error")
	}

	zeroCRUD := &CRUDCommandSpecBuilder{
		spec: &CRUDCommandSpec{
			CommandSpec:   CommandSpec{Name: "list", Short: "list items", RunE: "fn"},
			OperationType: "list",
		},
	}
	zeroCRUD.RegisterRunE("fn", func(*cobra.Command, []string) error { return nil })
	if _, err := zeroCRUD.Build(); err != nil {
		t.Fatalf("zero-value CRUDCommandSpecBuilder after RegisterRunE failed: %v", err)
	}
}

func TestCommandSpecBuilder_ResolveSpecPathContainment(t *testing.T) {
	projectRoot := t.TempDir()
	outsideDir := t.TempDir()
	outsideFile := filepath.Join(outsideDir, "outside.yaml")

	b := NewCommandSpecBuilder(&CommandSpec{Name: "root"}).
		WithProcessor(&stubSpecProcessor{root: projectRoot})

	// Absolute path outside project root must be blocked
	if _, err := b.resolveSpecPath(outsideFile); err == nil {
		t.Fatalf("expected absolute spec_ref outside project root (%s) to be blocked", outsideFile)
	}

	// Relative traversal escaping specsDir must be blocked
	specsDir := filepath.Join(projectRoot, "specs")
	bSpecs := NewCommandSpecBuilder(&CommandSpec{Name: "root"}).WithSpecsDir(specsDir)
	if _, err := bSpecs.resolveSpecPath("../outside.yaml"); err == nil {
		t.Fatal("expected relative spec_ref escaping specsDir to be blocked")
	}

	// Blank spec_ref rejected
	if _, err := bSpecs.resolveSpecPath("   "); err == nil {
		t.Fatal("expected blank spec_ref to be rejected")
	}

	// Valid path inside specsDir & projectRoot succeeds
	inside, err := NewCommandSpecBuilder(&CommandSpec{Name: "root"}).
		WithProcessor(&stubSpecProcessor{root: projectRoot}).
		WithSpecsDir(specsDir).
		resolveSpecPath("child.yaml")
	if err != nil {
		t.Fatalf("valid spec_ref failed: %v", err)
	}
	if !strings.HasPrefix(inside, specsDir) {
		t.Fatalf("resolved path %s does not stay under %s", inside, specsDir)
	}
}

func TestCommandSpecBuilder_CircularSpecRefDetected(t *testing.T) {
	specsDir := t.TempDir()
	aPath := filepath.Join(specsDir, "a.yaml")
	bPath := filepath.Join(specsDir, "b.yaml")

	aYAML := "name: a\nshort: cmd a\nsubcommands:\n  - name: b\n    spec_ref: b.yaml\n"
	bYAML := "name: b\nshort: cmd b\nsubcommands:\n  - name: a\n    spec_ref: a.yaml\n"
	if err := fileutil.WriteFile(aPath, []byte(aYAML), paths.FilePerm644); err != nil {
		t.Fatalf("WriteFile a: %v", err)
	}
	if err := fileutil.WriteFile(bPath, []byte(bYAML), paths.FilePerm644); err != nil {
		t.Fatalf("WriteFile b: %v", err)
	}

	rootSpec := &CommandSpec{
		Name:  "root",
		Short: "root cmd",
		Subcommands: []SubcommandSpec{
			{Name: "a", SpecRef: "a.yaml"},
		},
	}
	_, err := NewCommandSpecBuilder(rootSpec).WithSpecsDir(specsDir).Build()
	if err == nil || !strings.Contains(err.Error(), "circular spec_ref") {
		t.Fatalf("expected circular spec_ref error, got: %v", err)
	}
}

func TestCommandSpecBuilder_BuildArgsRejectsInvalidBounds(t *testing.T) {
	b := NewCommandSpecBuilder(&CommandSpec{Name: "root"})
	neg := -1
	one := 1
	two := 2

	cases := []*ArgsSpec{
		nil,
		{Type: "exact", Count: &neg},
		{Type: "minimum", Min: &neg},
		{Type: "maximum", Max: &neg},
		{Type: "range", Min: &neg, Max: &two},
		{Type: "range", Min: &two, Max: &one},
	}
	for i, tc := range cases {
		if _, err := b.buildArgs(tc); err == nil {
			t.Errorf("case %d (%+v): expected error, got nil", i, tc)
		}
	}
}
