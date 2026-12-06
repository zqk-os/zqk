package instance_builders

import "testing"

func TestInstanceGeneratorNilAndPathTraversalGuards(t *testing.T) {
	t.Parallel()

	var nilGen *InstanceGenerator
	if err := nilGen.GenerateInstance("goal", "GOAL-1", "1.0.0"); err == nil {
		t.Fatal("expected error for nil InstanceGenerator")
	}

	gen := NewInstanceGenerator(t.TempDir())
	if err := gen.GenerateInstance("goal", "../../escape", "1.0.0"); err == nil {
		t.Fatal("expected path traversal error for id '../../escape'")
	}
}
