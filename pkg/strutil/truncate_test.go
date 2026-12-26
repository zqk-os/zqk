package strutil

import (
	"testing"
	"unicode/utf8"
)

func TestTruncateRunes(t *testing.T) {
	tests := []struct {
		name   string
		in     string
		maxLen int
		want   string
	}{
		{"negative limit", "abcdef", -1, ""},
		{"zero limit", "abcdef", 0, ""},
		{"shorter than limit", "abc", 5, "abc"},
		{"equal to limit", "abcde", 5, "abcde"},
		{"empty", "", 3, ""},
		{"limit one cuts without ellipsis", "abcdef", 1, "a"},
		{"limit equal to ellipsis cuts without ellipsis", "abcdef", 3, "abc"},
		{"ellipsis included in limit", "abcdefgh", 6, "abc..."},
		{"unicode counted by rune", "日本語のテキスト", 5, "日本..."},
		{"unicode within limit", "日本語", 3, "日本語"},
		{"emoji counted by rune", "😀😁😂😃😄", 4, "😀..."},
		{"emoji limit two cuts without invalid utf8", "😀😁😂😃", 2, "😀😁"},
		{"cjk limit three cuts without ellipsis", "漢字仮名交じり", 3, "漢字仮"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := TruncateRunes(tt.in, tt.maxLen)
			if got != tt.want {
				t.Errorf("TruncateRunes(%q, %d) = %q, want %q", tt.in, tt.maxLen, got, tt.want)
			}
			if !utf8.ValidString(got) {
				t.Errorf("TruncateRunes(%q, %d) produced invalid UTF-8: %x", tt.in, tt.maxLen, got)
			}
			if tt.maxLen > 0 && utf8.RuneCountInString(got) > tt.maxLen {
				t.Errorf("TruncateRunes(%q, %d) = %q has %d runes, exceeding limit", tt.in, tt.maxLen, got, utf8.RuneCountInString(got))
			}
		})
	}
}

func TestTruncateRunesWithSuffix(t *testing.T) {
	tests := []struct {
		name   string
		in     string
		maxLen int
		want   string
	}{
		{"negative limit", "abcdef", -3, ""},
		{"zero limit", "abcdef", 0, ""},
		{"shorter than limit", "abc", 5, "abc"},
		{"equal to limit", "abcde", 5, "abcde"},
		{"suffix appended after limit", "abcdefgh", 4, "abcd..."},
		{"small limit keeps limit runes and suffix", "abcdef", 1, "a..."},
		{"unicode suffix appended after limit", "日本語のテキスト", 3, "日本語..."},
		{"unicode within limit", "日本語", 4, "日本語"},
		{"emoji suffix preserves utf8", "🚀🔥✨🎉", 2, "🚀🔥..."},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := TruncateRunesWithSuffix(tt.in, tt.maxLen)
			if got != tt.want {
				t.Errorf("TruncateRunesWithSuffix(%q, %d) = %q, want %q", tt.in, tt.maxLen, got, tt.want)
			}
			if !utf8.ValidString(got) {
				t.Errorf("TruncateRunesWithSuffix(%q, %d) produced invalid UTF-8: %x", tt.in, tt.maxLen, got)
			}
		})
	}
}
