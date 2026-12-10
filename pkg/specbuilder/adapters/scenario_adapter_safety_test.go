package adapters

import (
	"testing"
)

func TestScenarioAdapters_NilGuards(t *testing.T) {
	t.Parallel()

	var nilBuilderAdapter *ScenarioBuilderAdapter
	if nilBuilderAdapter.Build() != nil {
		t.Fatalf("expected nil Build on nil ScenarioBuilderAdapter")
	}
	if nilBuilderAdapter.GetBuilder() != nil {
		t.Fatalf("expected nil GetBuilder on nil ScenarioBuilderAdapter")
	}
	if NewScenarioBuilderAdapter(nil).Build() != nil {
		t.Fatalf("expected nil Build when underlying builder is nil")
	}

	var nilSpecAdapter *ScenarioSpecAdapter
	if err := nilSpecAdapter.Validate(); err == nil {
		t.Fatalf("expected validation error on nil ScenarioSpecAdapter")
	}
	if nilSpecAdapter.GetName() != "" {
		t.Fatalf("expected empty name on nil ScenarioSpecAdapter")
	}
	if nilSpecAdapter.GetSpec().Name != "" {
		t.Fatalf("expected zero spec on nil ScenarioSpecAdapter")
	}

	var nilValErr *ValidationError
	if nilValErr.Error() != "" {
		t.Fatalf("expected empty string for nil ValidationError")
	}

	factory := NewScenarioBuilderFactoryAdapter()
	if b := factory.CreateBuilder(nil); b == nil {
		t.Fatalf("expected non-nil builder adapter for nil spec")
	}
}
