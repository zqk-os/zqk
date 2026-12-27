package agentfeed

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestTruncateRunes_RuneSafeByteCut_GH3567(t *testing.T) {
	t.Parallel()

	const limit = 180
	budget := limit + len("…")
	cases := []struct {
		name, in, want string
		max            int
	}{
		{"two_byte", strings.Repeat("a", limit-1) + "é tail", strings.Repeat("a", limit-1) + "…", limit},
		{"three_byte", strings.Repeat("a", limit-1) + "日本 tail", strings.Repeat("a", limit-1) + "…", limit},
		{"four_byte", strings.Repeat("a", limit-2) + "🚀 tail", strings.Repeat("a", limit-2) + "…", limit},
		{"ascii_unchanged", strings.Repeat("a", limit+20), strings.Repeat("a", limit) + "…", limit},
		{"unlimited_keeps_text", "日本 tail", "日本 tail", 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := truncateRunes(tc.in, tc.max)
			if got != tc.want {
				t.Fatalf("truncateRunes() = %q, want %q", got, tc.want)
			}
			if !utf8.ValidString(got) || len(got) > budget {
				t.Fatalf("truncateRunes() = %q: valid UTF-8 %v, %d bytes (budget %d)", got, utf8.ValidString(got), len(got), budget)
			}
		})
	}
}

func TestAlertUnrepairedWake_NotificationBodyValidUTF8_GH3567(t *testing.T) {
	var body string
	desktopNotifyMu.Lock()
	prev := desktopNotifyFn
	desktopNotifyFn = func(_, b string) error {
		body = b
		return nil
	}
	desktopNotifyMu.Unlock()
	t.Cleanup(func() {
		desktopNotifyMu.Lock()
		desktopNotifyFn = prev
		desktopNotifyMu.Unlock()
	})

	AlertUnrepairedWakeForProject(t.TempDir(), "AFE-1", strings.Repeat("x", 179)+"日本語の詳細", UnrepairedWakeStampNotLive)
	if !utf8.ValidString(body) {
		t.Fatalf("notification body is not valid UTF-8: %q", body)
	}
	if !strings.Contains(body, strings.Repeat("x", 179)+"…") {
		t.Fatalf("notification body lost the rune-safe detail cut: %q", body)
	}
}
