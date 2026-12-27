package errorsuggest

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestTruncateHint_RuneSafeByteCut_GH3567(t *testing.T) {
	t.Parallel()

	const limit = 80
	keep := limit - len("...")
	cases := []struct{ name, in, want string }{
		{"two_byte", strings.Repeat("h", keep-1) + "é tail", strings.Repeat("h", keep-1) + "..."},
		{"three_byte", strings.Repeat("h", keep-1) + "日本 tail", strings.Repeat("h", keep-1) + "..."},
		{"four_byte", strings.Repeat("h", keep-2) + "🚀 tail", strings.Repeat("h", keep-2) + "..."},
		{"ascii_unchanged", strings.Repeat("h", limit+20), strings.Repeat("h", keep) + "..."},
		{"within_limit", "Vérifiez 日本", "Vérifiez 日本"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := truncateHint(tc.in, limit)
			if got != tc.want {
				t.Fatalf("truncateHint() = %q, want %q", got, tc.want)
			}
			if !utf8.ValidString(got) || len(got) > limit {
				t.Fatalf("truncateHint() = %q: valid UTF-8 %v, %d bytes (budget %d)", got, utf8.ValidString(got), len(got), limit)
			}
		})
	}
}
