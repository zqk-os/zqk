package secretpatterns

import (
	"testing"
	"unicode/utf8"
)

func TestRedact_UTF8SafeAndShortRunes(t *testing.T) {
	t.Parallel()

	// 6 multi-byte runes (12 bytes): must redact all 6 runes, not slice raw bytes
	shortUTF8 := "éééééé"
	if got := Redact(shortUTF8); got != "******" {
		t.Fatalf("expected 6 asterisks for 6-rune UTF-8 secret, got %q", got)
	}

	// 12 multi-byte runes: must preserve valid UTF-8 boundary runes
	longUTF8 := "αβγδεζηθικλμ"
	got := Redact(longUTF8)
	if !utf8.ValidString(got) {
		t.Fatalf("expected valid UTF-8 after Redact, got %q", got)
	}
	if got != "αβγδ****ικλμ" {
		t.Fatalf("expected αβγδ****ικλμ, got %q", got)
	}
}
