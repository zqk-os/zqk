package reporting

import (
	"context"
	"testing"
)

// nilContext is a nil context for calls that intentionally pass or clear a nil context.
var nilContext context.Context

func TestConsoleReporter_NilContextSafety(t *testing.T) {
	t.Parallel()
	r := NewConsoleReporter()
	if err := r.Report(nilContext, ProgressReport{PlanID: "P-1", Impact: "high", Summary: "ok"}); err != nil {
		t.Fatalf("expected nil-context Report to succeed, got %v", err)
	}
}
