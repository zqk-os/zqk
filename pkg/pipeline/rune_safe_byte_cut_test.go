package pipeline

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestTruncateMetricLabel_RuneSafeByteCut_GH3567(t *testing.T) {
	t.Parallel()

	const limit = maxIdempotencyLen
	cases := []struct {
		name, in, want string
		max            int
	}{
		{"two_byte", strings.Repeat("k", limit-1) + "é-tail", strings.Repeat("k", limit-1), limit},
		{"three_byte", strings.Repeat("k", limit-1) + "日本-tail", strings.Repeat("k", limit-1), limit},
		{"four_byte", strings.Repeat("k", limit-2) + "🚀-tail", strings.Repeat("k", limit-2), limit},
		{"ascii_unchanged", strings.Repeat("k", limit+20), strings.Repeat("k", limit), limit},
		{"unlimited_keeps_label", "clé-日本", "clé-日本", 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := truncateMetricLabel(tc.in, tc.max)
			if got != tc.want {
				t.Fatalf("truncateMetricLabel() = %q, want %q", got, tc.want)
			}
			if !utf8.ValidString(got) || (tc.max > 0 && len(got) > tc.max) {
				t.Fatalf("truncateMetricLabel() = %q: valid UTF-8 %v, %d bytes (budget %d)", got, utf8.ValidString(got), len(got), tc.max)
			}
		})
	}
}

func TestStandardPipelineBucketing_IdempotencyLabelValidUTF8_GH3567(t *testing.T) {
	t.Parallel()

	pctx := &Context{IdempotencyKey: strings.Repeat("k", maxIdempotencyLen-1) + "日本"}
	got := StandardPipelineBucketing{}.Buckets(pctx, "stage", "ok")[bucketIdempotency]
	if want := strings.Repeat("k", maxIdempotencyLen-1); got != want {
		t.Fatalf("idempotency bucket = %q, want %q", got, want)
	}
}
