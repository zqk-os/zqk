package eval

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestTruncateExcerpt_RuneSafeByteCut_GH3567(t *testing.T) {
	t.Parallel()

	const limit = 160
	keep := limit - len("...")
	cases := []struct{ name, in, want string }{
		{"two_byte", strings.Repeat("x", keep-1) + "é tail", strings.Repeat("x", keep-1) + "..."},
		{"three_byte", strings.Repeat("x", keep-1) + "日本 tail", strings.Repeat("x", keep-1) + "..."},
		{"four_byte", strings.Repeat("x", keep-2) + "🚀 tail", strings.Repeat("x", keep-2) + "..."},
		{"ascii_unchanged", "\n" + strings.Repeat("x", limit+20) + "\n", strings.Repeat("x", keep) + "..."},
		{"within_limit", " ligne\nsuivante 日本 ", "ligne suivante 日本"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := truncateExcerpt(tc.in, limit)
			if got != tc.want {
				t.Fatalf("truncateExcerpt() = %q, want %q", got, tc.want)
			}
			if !utf8.ValidString(got) || len(got) > limit {
				t.Fatalf("truncateExcerpt() = %q: valid UTF-8 %v, %d bytes (budget %d)", got, utf8.ValidString(got), len(got), limit)
			}
		})
	}
}
