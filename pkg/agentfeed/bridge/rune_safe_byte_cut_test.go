package bridge

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestSanitizeErrorSummary_RuneSafeByteCut_GH3567(t *testing.T) {
	t.Parallel()

	prefix := func(n int) string { return strings.Repeat("err ", n/4) + strings.Repeat("e", n%4) }
	cases := []struct{ name, in, want string }{
		{"two_byte", prefix(maxErrorSummaryLen-1) + "é tail", prefix(maxErrorSummaryLen - 1)},
		{"three_byte", prefix(maxErrorSummaryLen-1) + "日本 tail", prefix(maxErrorSummaryLen - 1)},
		{"four_byte", prefix(maxErrorSummaryLen-2) + "🚀 tail", prefix(maxErrorSummaryLen - 2)},
		{"ascii_unchanged", prefix(maxErrorSummaryLen + 40), prefix(maxErrorSummaryLen)},
		{"within_limit", "  délai dépassé  ", "délai dépassé"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := sanitizeErrorSummary(tc.in)
			if got != tc.want {
				t.Fatalf("sanitizeErrorSummary() = %q, want %q", got, tc.want)
			}
			if !utf8.ValidString(got) || len(got) > maxErrorSummaryLen {
				t.Fatalf("sanitizeErrorSummary() = %q: valid UTF-8 %v, %d bytes (budget %d)", got, utf8.ValidString(got), len(got), maxErrorSummaryLen)
			}
		})
	}
}
