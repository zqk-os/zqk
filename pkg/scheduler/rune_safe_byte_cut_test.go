package scheduler

import (
	"strings"
	"testing"
	"unicode/utf8"
)

type runeSafeCutCaseGH3567 struct{ name, in, want string }

func runeSafeCutCasesGH3567(limit int, marker string) []runeSafeCutCaseGH3567 {
	return []runeSafeCutCaseGH3567{
		{"two_byte", strings.Repeat("o", limit-1) + "é tail", strings.Repeat("o", limit-1) + marker},
		{"three_byte", strings.Repeat("o", limit-1) + "日本 tail", strings.Repeat("o", limit-1) + marker},
		{"four_byte", strings.Repeat("o", limit-2) + "🚀 tail", strings.Repeat("o", limit-2) + marker},
		{"ascii_unchanged", strings.Repeat("o", limit+20), strings.Repeat("o", limit) + marker},
		{"within_limit", "sortie 日本", "sortie 日本"},
	}
}

func runRuneSafeCutCasesGH3567(t *testing.T, limit int, marker string, cut func(string, int) string) {
	t.Helper()
	budget := limit + len(marker)
	for _, tc := range runeSafeCutCasesGH3567(limit, marker) {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := cut(tc.in, limit)
			if got != tc.want {
				t.Fatalf("cut() = %q, want %q", got, tc.want)
			}
			if !utf8.ValidString(got) || len(got) > budget {
				t.Fatalf("cut() = %q: valid UTF-8 %v, %d bytes (budget %d)", got, utf8.ValidString(got), len(got), budget)
			}
		})
	}
}

func TestTruncateOutput_RuneSafeByteCut_GH3567(t *testing.T) {
	t.Parallel()
	runRuneSafeCutCasesGH3567(t, 500, "... (truncated)", truncateOutput)
}

func TestTruncateOrchestrateOutputPreview_RuneSafeByteCut_GH3567(t *testing.T) {
	t.Parallel()
	runRuneSafeCutCasesGH3567(t, 2000, "…", truncateOrchestrateOutputPreview)
	if got := truncateOrchestrateOutputPreview("日本 tail", 0); got != "日本 tail" {
		t.Fatalf("unlimited preview = %q, want input unchanged", got)
	}
}
