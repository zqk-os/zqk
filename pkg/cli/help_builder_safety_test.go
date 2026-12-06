package cli

import (
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

func TestHelpBuilderEmitsExamplesHeaderForManualExamples(t *testing.T) {
	out := NewHelpBuilder().
		WithDescription("Manage goals").
		AddExample("# List goals", "%s object list goal").
		Build()

	if !strings.Contains(out, "Examples:") {
		t.Fatalf("expected 'Examples:' header in built help text, got:\n%s", out)
	}
	if !strings.Contains(out, "# List goals") {
		t.Fatalf("expected example comment in built help text, got:\n%s", out)
	}
}

func TestHelpBuilderNilAndZeroValueSafety(t *testing.T) {
	var nilBuilder *HelpBuilder
	if nilBuilder.ExcludeFlag("x") != nil || nilBuilder.ExcludeFlags("x") != nil || nilBuilder.CategorizeFlag("cat", "x") != nil {
		t.Fatalf("expected nil from nil HelpBuilder setters")
	}
	if got := nilBuilder.Build(); got != emptyValue {
		t.Fatalf("expected empty string from nil Build(), got %q", got)
	}
	nilBuilder.ApplyToCommand(&cobra.Command{Use: "test"})
	NewHelpBuilder().ApplyToCommand(nil)

	// Zero-value builder must not panic on map writes.
	zero := &HelpBuilder{}
	zero.ExcludeFlag("hidden").ExcludeFlags("a", "b").CategorizeFlag("Zebra", "f").CategorizeFlag("Alpha", "f")
	if got := zero.getFlagCategory("f"); got != "Alpha" {
		t.Fatalf("expected deterministic lexicographically first category 'Alpha', got %q", got)
	}
}
