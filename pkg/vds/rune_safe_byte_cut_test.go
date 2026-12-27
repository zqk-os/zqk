package vds

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestTruncate_RuneSafeByteCut_GH3567(t *testing.T) {
	t.Parallel()

	const limit = 80
	keep := limit - 1
	budget := keep + len("…")
	cases := []struct{ name, in, want string }{
		{"two_byte", strings.Repeat("a", keep-1) + "é tail", strings.Repeat("a", keep-1) + "…"},
		{"three_byte", strings.Repeat("a", keep-1) + "日本 tail", strings.Repeat("a", keep-1) + "…"},
		{"four_byte", strings.Repeat("a", keep-2) + "🚀 tail", strings.Repeat("a", keep-2) + "…"},
		{"ascii_unchanged", "  " + strings.Repeat("a", keep+20) + "  ", strings.Repeat("a", keep) + "…"},
		{"within_limit", " " + strings.Repeat("é", limit/2) + " ", strings.Repeat("é", limit/2)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := truncate(tc.in, limit)
			if got != tc.want {
				t.Fatalf("truncate() = %q, want %q", got, tc.want)
			}
			if !utf8.ValidString(got) || len(got) > budget {
				t.Fatalf("truncate() = %q: valid UTF-8 %v, %d bytes (budget %d)", got, utf8.ValidString(got), len(got), budget)
			}
		})
	}
}
