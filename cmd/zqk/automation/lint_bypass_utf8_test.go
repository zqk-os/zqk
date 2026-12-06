package automation

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestTruncateUTF8_PreservesMultiByteBoundaries(t *testing.T) {
	t.Parallel()

	// 120 multi-byte runes (480 bytes): byte slicing at 100 would split a 4-byte rune.
	msg := strings.Repeat("🚀", 120)
	got := truncateUTF8(msg, 100)
	if !utf8.ValidString(got) {
		t.Fatalf("truncateUTF8 produced invalid UTF-8")
	}
	if utf8.RuneCountInString(got) != 100 {
		t.Fatalf("expected 100 runes, got %d", utf8.RuneCountInString(got))
	}

	if got := truncateUTF8("short", 10); got != "short" {
		t.Fatalf("expected unchanged short string, got %q", got)
	}
	if got := truncateUTF8("abc", 0); got != "" {
		t.Fatalf("expected empty string for maxRunes=0, got %q", got)
	}
}
