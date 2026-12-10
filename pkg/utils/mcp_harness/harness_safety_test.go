package mcp_harness

import "testing"

func TestHarness_NilSafety(t *testing.T) {
	t.Parallel()

	var nilHarness *Harness
	nilHarness.RegisterTool(ToolRegistration{Name: "noop"})
	if err := nilHarness.Serve(); err == nil {
		t.Fatalf("expected error from nil Harness.Serve")
	}

	emptyHarness := &Harness{}
	emptyHarness.RegisterTool(ToolRegistration{Name: "noop"})
	if err := emptyHarness.Serve(); err == nil {
		t.Fatalf("expected error from zero-value Harness.Serve")
	}
}
