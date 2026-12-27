package pipeline

import (
	"context"
	"testing"

	"github.com/zqk-os/zqk/pkg/strutil"
)

func TestPipelineHelpersEdgeCoverage(t *testing.T) {
	// truncateMetricRunes truncation and non-positive max guard.
	if got := strutil.CutRunes("abcdef", 3); got != "abc" {
		t.Fatalf("truncateMetricRunes = %q, want abc", got)
	}
	if got := strutil.CutRunes("ab", 0); got != "" {
		t.Fatalf("truncateMetricRunes max=0 = %q, want empty", got)
	}

	// resolveMetricsConfig fills nil Strategy with StandardPipelineBucketing.
	resolved := resolveMetricsConfig(&MetricsConfig{Sink: LoggerMetricsSink{}})
	if resolved == nil || resolved.Strategy == nil {
		t.Fatalf("expected non-nil resolved config with default strategy, got %+v", resolved)
	}

	// NewHyperScaleOrchestrator clamps non-positive concurrency to 1; Orchestrate validates empty/nil inputs.
	h := NewHyperScaleOrchestrator(0)
	if h.MaxConcurrentAgents != 1 {
		t.Fatalf("MaxConcurrentAgents = %d, want 1", h.MaxConcurrentAgents)
	}
	if err := h.Orchestrate(context.Background(), nil, nil); err != nil {
		t.Fatalf("Orchestrate empty tasks: %v", err)
	}
	if err := h.Orchestrate(context.Background(), []string{"T-1"}, nil); err == nil {
		t.Fatalf("expected error for nil dispatchFn")
	}

	// outcomeKeyConstSuffix override branch.
	if got := outcomeKeyConstSuffix("output_csv"); got != "OutputCSV" {
		t.Fatalf("outcomeKeyConstSuffix(output_csv) = %q, want OutputCSV", got)
	}
}
