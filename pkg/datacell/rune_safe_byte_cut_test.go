package datacell

import (
	"strings"
	"testing"
	"unicode/utf8"
)

type runeSafeCutCaseGH3567 struct{ name, in, want string }

func runeSafeCutCasesGH3567(limit int) []runeSafeCutCaseGH3567 {
	return []runeSafeCutCaseGH3567{
		{"two_byte", strings.Repeat("a", limit-1) + "é tail", strings.Repeat("a", limit-1)},
		{"three_byte", strings.Repeat("a", limit-1) + "日本 tail", strings.Repeat("a", limit-1)},
		{"four_byte", strings.Repeat("a", limit-2) + "🚀 tail", strings.Repeat("a", limit-2)},
		{"ascii_unchanged", strings.Repeat("a", limit+20), strings.Repeat("a", limit)},
		{"within_limit", "délai 日本", "délai 日本"},
	}
}

func runRuneSafeCutCasesGH3567(t *testing.T, limit int, cut func(string) string) {
	t.Helper()
	for _, tc := range runeSafeCutCasesGH3567(limit) {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := cut(tc.in)
			if got != tc.want {
				t.Fatalf("cut() = %q, want %q", got, tc.want)
			}
			if !utf8.ValidString(got) || len(got) > limit {
				t.Fatalf("cut() = %q: valid UTF-8 %v, %d bytes (budget %d)", got, utf8.ValidString(got), len(got), limit)
			}
		})
	}
}

func TestTruncateStewardEnqueueDetail_RuneSafeByteCut_GH3567(t *testing.T) {
	t.Parallel()
	runRuneSafeCutCasesGH3567(t, StewardEnqueueDetailMaxBytes, truncateStewardEnqueueDetail)
}

func TestTruncateStewardMetricDetail_RuneSafeByteCut_GH3567(t *testing.T) {
	t.Parallel()
	runRuneSafeCutCasesGH3567(t, stewardMetricDetailMax, truncateStewardMetricDetail)
}
