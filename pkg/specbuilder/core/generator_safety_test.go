package core

import (
	"testing"
)

type nilReturningFactory struct{}

func (nilReturningFactory) CreateBuilder(TestSpec) Builder[TestArtifact] { return nil }

func TestBaseGenerator_NilAndTraversalGuards(t *testing.T) {
	var nilBG *BaseGenerator[TestSpec, TestArtifact]
	nilBG.SetOutputDir("/tmp")
	if nilBG.GetOutputDir() != "" {
		t.Fatalf("expected empty output dir for nil BaseGenerator")
	}
	nilBG.SetConstantsGenerator(nil)
	if nilBG.GetConstantsGenerator() != nil {
		t.Fatalf("expected nil constants generator for nil BaseGenerator")
	}
	if _, err := nilBG.GenerateFromSpec(TestSpec{Name: "a"}); err == nil {
		t.Fatalf("expected error from nil GenerateFromSpec")
	}
	if _, err := nilBG.GenerateFromSpecs([]TestSpec{{Name: "a"}}); err == nil {
		t.Fatalf("expected error from nil GenerateFromSpecs")
	}
	if err := nilBG.GenerateAndWriteFromSpec(TestSpec{Name: "a"}, "a.yaml"); err == nil {
		t.Fatalf("expected error from nil GenerateAndWriteFromSpec")
	}
	if err := nilBG.GenerateAndWriteFromSpecs([]TestSpec{{Name: "a"}}); err == nil {
		t.Fatalf("expected error from nil GenerateAndWriteFromSpecs")
	}
	if _, err := nilBG.GenerateConstants(TestSpec{Name: "a"}); err == nil {
		t.Fatalf("expected error from nil GenerateConstants")
	}
	if _, err := nilBG.GenerateConstantsFromSpecs([]TestSpec{{Name: "a"}}); err == nil {
		t.Fatalf("expected error from nil GenerateConstantsFromSpecs")
	}

	nilBuilderBG := NewBaseGenerator[TestSpec, TestArtifact](nilReturningFactory{}, newMockWriter(), t.TempDir())
	if _, err := nilBuilderBG.GenerateFromSpec(TestSpec{Name: "a"}); err == nil {
		t.Fatalf("expected error when factory returns nil builder")
	}

	bg := NewBaseGenerator[TestSpec, TestArtifact](&TestBuilderFactory{}, newMockWriter(), t.TempDir())
	if err := bg.GenerateAndWriteFromSpec(TestSpec{Name: "escape"}, "../../escape.yaml"); err == nil {
		t.Fatalf("expected traversal filePath to fail closed")
	}
	if err := bg.GenerateAndWriteFromSpec(TestSpec{Name: "abs"}, "/tmp/escape.yaml"); err == nil {
		t.Fatalf("expected absolute filePath to fail closed")
	}
}

func TestSanitizeFilename_PreventsDotTraversal(t *testing.T) {
	cases := map[string]string{
		".":          "unnamed",
		"..":         "unnamed",
		"...":        "unnamed",
		"../etc":     "etc",
		"..foo..bar": "foo.bar",
	}
	for in, want := range cases {
		if got := SanitizeFilename(in); got != want {
			t.Errorf("SanitizeFilename(%q) = %q, want %q", in, got, want)
		}
	}
}
