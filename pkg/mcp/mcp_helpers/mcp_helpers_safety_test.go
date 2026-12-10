package mcp_helpers

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestSanitizeToolName_LengthInvariantAndUTF8Safety(t *testing.T) {
	// Oversized first segment followed by underscore must still respect 53-byte limit.
	oversizedFirst := strings.Repeat("a", 60) + "_tail"
	got := SanitizeToolName(oversizedFirst)
	if len(got) > maxToolNameLength {
		t.Fatalf("expected len <= %d for oversized first segment, got %d (%q)", maxToolNameLength, len(got), got)
	}

	// Multi-byte UTF-8 input must truncate on valid rune boundary without splitting runes.
	utf8Input := strings.Repeat("é", 40) // 80 bytes
	gotUTF8 := SanitizeToolName(utf8Input)
	if len(gotUTF8) > maxToolNameLength {
		t.Fatalf("expected len <= %d for UTF-8 input, got %d", maxToolNameLength, len(gotUTF8))
	}
	if !utf8.ValidString(gotUTF8) {
		t.Fatalf("expected valid UTF-8 after truncation, got %q", gotUTF8)
	}

	// Normal multi-part path still preserves segments cleanly.
	normal := SanitizeToolName("object list <id> [--cascade] | extra")
	if normal != "object_list_extra" {
		t.Fatalf("expected object_list_extra, got %q", normal)
	}
}
