package mcp_helpers

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestSanitizeToolNameEnforcesLimitAndUTF8Boundaries(t *testing.T) {
	// First segment alone exceeding 53 runes with additional segments must still be truncated to <= 53.
	overlongFirst := strings.Repeat("a", 60) + " second"
	got := SanitizeToolName(overlongFirst)
	if utf8.RuneCountInString(got) != 53 {
		t.Fatalf("expected 53 runes for overlong first segment, got %d (%q)", utf8.RuneCountInString(got), got)
	}

	// Single-part multibyte UTF-8 must truncate on rune boundaries and remain valid UTF-8.
	multibyte := strings.Repeat("é", 60)
	gotUTF8 := SanitizeToolName(multibyte)
	if !utf8.ValidString(gotUTF8) {
		t.Fatalf("expected valid UTF-8 after truncation, got %q", gotUTF8)
	}
	if utf8.RuneCountInString(gotUTF8) != 53 {
		t.Fatalf("expected 53 runes, got %d", utf8.RuneCountInString(gotUTF8))
	}

	// Multi-part command keeps as many whole segments as fit within 53 runes.
	multi := "object list <id> [--cascade] | verylongsegmentname1 verylongsegmentname2 verylongsegmentname3"
	gotMulti := SanitizeToolName(multi)
	if utf8.RuneCountInString(gotMulti) > 53 {
		t.Fatalf("expected <= 53 runes, got %d (%q)", utf8.RuneCountInString(gotMulti), gotMulti)
	}
	if gotMulti != "object_list_verylongsegmentname1_verylongsegmentname2" {
		t.Fatalf("unexpected sanitized multi-part name: %q", gotMulti)
	}

	// Empty and whitespace-only inputs.
	if got := SanitizeToolName("   <id> [--flag]  "); got != "" {
		t.Fatalf("expected empty string, got %q", got)
	}
}
