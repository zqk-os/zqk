package reporting

import "testing"

func TestConsoleReporter_NilContextSafety(t *testing.T) {
	t.Parallel()
	r := NewConsoleReporter()
	if err := r.Report(nil, ProgressReport{PlanID: "P-1", Impact: "high", Summary: "ok"}); err != nil {
		t.Fatalf("expected nil-context Report to succeed, got %v", err)
	}
}
