package logging

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestTruncateLoggedText_RuneSafeByteCut_GH3567(t *testing.T) {
	t.Parallel()

	const marker = "…[truncated]"
	limit := maxLoggedErrorTextBytes
	budget := limit + len(marker)
	cases := []struct{ name, in, want string }{
		{"two_byte", strings.Repeat("a", limit-1) + "é tail", strings.Repeat("a", limit-1) + marker},
		{"three_byte", strings.Repeat("a", limit-1) + "日本 tail", strings.Repeat("a", limit-1) + marker},
		{"four_byte", strings.Repeat("a", limit-2) + "🚀 tail", strings.Repeat("a", limit-2) + marker},
		{"ascii_unchanged", strings.Repeat("a", limit+20), strings.Repeat("a", limit) + marker},
		{"within_limit", "échec 日本", "échec 日本"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := truncateLoggedText(tc.in)
			if got != tc.want {
				t.Fatalf("truncateLoggedText() = %d bytes (valid UTF-8 %v), want %d bytes", len(got), utf8.ValidString(got), len(tc.want))
			}
			if !utf8.ValidString(got) || len(got) > budget {
				t.Fatalf("truncateLoggedText(): valid UTF-8 %v, %d bytes (budget %d)", utf8.ValidString(got), len(got), budget)
			}
		})
	}
}

func TestErrorTextField_ValidUTF8_GH3567(t *testing.T) {
	t.Parallel()

	f := ErrorTextField(strings.Repeat("a", maxLoggedErrorTextBytes-2) + "🚀 tail")
	got, ok := f.Value.(string)
	if !ok || !utf8.ValidString(got) {
		t.Fatalf("ErrorTextField value is not valid UTF-8 text: %T", f.Value)
	}
	if want := strings.Repeat("a", maxLoggedErrorTextBytes-2) + "…[truncated]"; got != want {
		t.Fatalf("ErrorTextField value = %d bytes, want %d", len(got), len(want))
	}
}
