package context

import (
	"testing"
)

func TestContextBuilderNilAndZeroValueSafety(t *testing.T) {
	var nilBuilder *ContextBuilder
	if nilBuilder.AddContext(&Context{}, "a") != nil {
		t.Fatalf("nil AddContext should return nil")
	}
	if nilBuilder.SetRoot(&Context{}, "r") != nil {
		t.Fatalf("nil SetRoot should return nil")
	}
	if nilBuilder.AddChild(&Context{}, "c") != nil {
		t.Fatalf("nil AddChild should return nil")
	}
	if _, err := nilBuilder.AddNestedChild("r", &Context{}, "n"); err == nil {
		t.Fatalf("nil AddNestedChild should return error")
	}
	if _, err := nilBuilder.Build(); err == nil {
		t.Fatalf("nil Build should return error")
	}
	if nilBuilder.GetNode("r") != nil {
		t.Fatalf("nil GetNode should return nil")
	}
	if nilBuilder.SetMode(ModeHybrid) != nil {
		t.Fatalf("nil SetMode should return nil")
	}

	// Zero-value builder with nil processor and nil nodes/children must not panic.
	zeroBuilder := &ContextBuilder{
		mode:  ModeHierarchical,
		nodes: []*ContextNode{nil},
		root: &ContextNode{
			Name:     "root",
			Context:  &Context{layers: make(map[ContextLayer]map[string]any)},
			Children: []*ContextNode{nil},
		},
	}
	if zeroBuilder.GetNode("missing") != nil {
		t.Fatalf("GetNode(missing) should return nil")
	}
	if _, err := zeroBuilder.Build(); err != nil {
		t.Fatalf("zero-value hierarchical Build failed: %v", err)
	}
}

func TestContextChainAdapterNilSafety(t *testing.T) {
	var nilAdapter *ContextChainAdapter
	if nilAdapter.GetContext() != nil {
		t.Fatalf("nil GetContext should return nil")
	}
	if nilAdapter.GetPrecedence() != 0 {
		t.Fatalf("nil GetPrecedence should return 0")
	}
	nilAdapter.SetPrecedence(10)
	if nilAdapter.GetDepth() != 0 {
		t.Fatalf("nil GetDepth should return 0")
	}
	nilAdapter.SetDepth(2)
	if errs := nilAdapter.Validate(); len(errs) == 0 {
		t.Fatalf("nil Validate should return validation error")
	}

	valid := NewContextChainAdapter(&Context{Format: "json", layers: make(map[ContextLayer]map[string]any)}, 10, 0)
	if merged := nilAdapter.Merge(valid); merged != valid {
		t.Fatalf("nil.Merge(valid) should return valid")
	}
	if merged := valid.Merge(nilAdapter); merged != valid {
		t.Fatalf("valid.Merge(typed-nil) should return valid")
	}
}

func TestContextNodeAdapterNilSafety(t *testing.T) {
	var nilAdapter *ContextNodeAdapter
	if nilAdapter.GetNode() != nil {
		t.Fatalf("nil GetNode should return nil")
	}
	if nilAdapter.GetPrecedence() != 0 {
		t.Fatalf("nil GetPrecedence should return 0")
	}
	nilAdapter.SetPrecedence(10)
	if nilAdapter.GetDepth() != 0 {
		t.Fatalf("nil GetDepth should return 0")
	}
	nilAdapter.SetDepth(2)
	if errs := nilAdapter.Validate(); len(errs) == 0 {
		t.Fatalf("nil Validate should return validation error")
	}

	target := NewContextNodeAdapter(&ContextNode{
		Name:    "parent",
		Context: &Context{Format: "yaml", layers: make(map[ContextLayer]map[string]any)},
	}, 20, 0)
	if merged := nilAdapter.Merge(target); merged != target {
		t.Fatalf("nil.Merge(target) should return target")
	}
	if merged := target.Merge(nilAdapter); merged != target {
		t.Fatalf("target.Merge(typed-nil) should return target")
	}

	// Non-nil adapter with nil node must not panic when merging into target.
	emptySource := NewContextNodeAdapter(nil, 10, 1)
	merged := emptySource.Merge(target)
	mergedAdapter, ok := merged.(*ContextNodeAdapter)
	if !ok || mergedAdapter == nil || mergedAdapter.GetNode() == nil {
		t.Fatalf("expected non-nil merged ContextNodeAdapter, got %#v", merged)
	}
	if mergedAdapter.GetNode().Name != "parent" {
		t.Fatalf("merged node Name = %q, want %q", mergedAdapter.GetNode().Name, "parent")
	}
}

func TestProfileLoaderNilAndBlankGuards(t *testing.T) {
	var nilLoader *ProfileLoader
	nilLoader.ClearCache()
	if _, err := nilLoader.LoadProfileWithInheritance("human"); err == nil {
		t.Fatalf("nil LoadProfileWithInheritance should fail")
	}
	if err := nilLoader.ApplyNamedProfile(&Context{}, "human"); err == nil {
		t.Fatalf("nil ApplyNamedProfile should fail")
	}

	zeroLoader := &ProfileLoader{}
	zeroLoader.ClearCache()
	if _, err := zeroLoader.LoadProfileWithInheritance("human"); err == nil {
		t.Fatalf("zero-value LoadProfileWithInheritance should fail")
	}
	if err := zeroLoader.ApplyNamedProfile(&Context{}, "human"); err == nil {
		t.Fatalf("zero-value ApplyNamedProfile should fail")
	}

	loader := NewProfileLoader(t.TempDir())
	if _, err := loader.LoadProfileWithInheritance("   "); err == nil {
		t.Fatalf("blank profileFile should fail")
	}
	if err := loader.ApplyNamedProfile(&Context{}, "   "); err == nil {
		t.Fatalf("blank profile should fail")
	}
	if convertCLIProfileToSpec(nil) != nil {
		t.Fatalf("convertCLIProfileToSpec(nil) should return nil")
	}
}
