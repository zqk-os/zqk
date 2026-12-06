package plugins

import (
	"context"
	"testing"
)

func TestPlugins_SliceTraversalDepthAndTypedNilMapGuards(t *testing.T) {
	gp := NewGraphExclusiveStatePlugin()

	// Restricted paths inside []string or []any slices must be caught.
	if _, err := gp.Execute(context.Background(), map[string]any{
		"paths": []string{"docs/ok.md", ".gemini/brain/plan.md"},
	}); err == nil {
		t.Fatal("expected restricted path in []string to be rejected")
	}
	if _, err := gp.Execute(context.Background(), map[string]any{
		"items": []any{map[string]any{"nested": ".claude/settings.json"}},
	}); err == nil {
		t.Fatal("expected restricted path in nested []any to be rejected")
	}

	// Typed nil performance_metrics map must not panic.
	pm := NewPerformanceMetricsPlugin()
	var typedNil map[string]any
	out, err := pm.Execute(context.Background(), map[string]any{
		"performance_metrics": typedNil,
	})
	if err != nil {
		t.Fatalf("PerformanceMetricsPlugin.Execute with typed nil map failed: %v", err)
	}
	if err := pm.Validate(context.Background(), out); err != nil {
		t.Fatalf("PerformanceMetricsPlugin.Validate failed: %v", err)
	}
}
