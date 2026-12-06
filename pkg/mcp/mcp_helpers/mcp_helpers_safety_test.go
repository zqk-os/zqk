package mcp_helpers

import (
	"strings"
	"testing"
)

func TestSanitizeToolNameEnforcesMaxLengthWhenFirstSegmentExceedsLimit(t *testing.T) {
	t.Parallel()

	longFirstSegment := strings.Repeat("a", 65) + " subcommand"
	got := SanitizeToolName(longFirstSegment)
	if len(got) != 53 {
		t.Fatalf("expected length 53 when first segment exceeds limit, got %d (%q)", len(got), got)
	}
	if got != strings.Repeat("a", 53) {
		t.Fatalf("unexpected truncated name: %q", got)
	}

	withPlaceholders := "object   list <id1,id2> [--cascade] | extra"
	got2 := SanitizeToolName(withPlaceholders)
	if got2 != "object_list_extra" {
		t.Fatalf("expected 'object_list_extra', got %q", got2)
	}
}
