package mcp_harness

import (
	"os"
	"testing"
)

func TestNewHarness_Defaults(t *testing.T) {
	h := NewHarness(HarnessOptions{Name: "test-harness", Version: "0.0.1"})
	if h == nil {
		t.Fatal("NewHarness returned nil")
	}
	if h.Name != "test-harness" || h.Version != "0.0.1" {
		t.Fatalf("got name=%q version=%q", h.Name, h.Version)
	}
	if h.server == nil {
		t.Fatal("expected MCP server")
	}
	h.RegisterTool(ToolRegistration{
		Name:        "noop",
		Description: "test tool",
	})
}

func TestHarness_ExplicitRootAndServeEOF(t *testing.T) {
	root := t.TempDir()
	h := NewHarness(HarnessOptions{
		Name:        "explicit-root-harness",
		Version:     "1.2.3",
		ProjectRoot: root,
	})
	if h == nil || h.server == nil {
		t.Fatal("expected non-nil harness and server")
	}

	// Redirect os.Stdin to an immediately closed pipe so Serve() returns cleanly on EOF.
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe failed: %v", err)
	}
	_ = w.Close()
	origStdin := os.Stdin
	os.Stdin = r
	t.Cleanup(func() {
		os.Stdin = origStdin
		_ = r.Close()
	})

	if err := h.Serve(); err != nil {
		t.Fatalf("Serve() on EOF stdin returned unexpected error: %v", err)
	}
}
