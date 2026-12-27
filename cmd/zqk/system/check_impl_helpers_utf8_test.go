package system

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestTruncatePreviewUTF8_AndNilLogFinalDebugState(t *testing.T) {
	t.Parallel()

	// Nil CheckObjectContext must not panic.
	logFinalDebugState(nil, map[string]any{"body": "hello"})
	logFinalDebugState(&CheckObjectContext{}, map[string]any{"body": "hello"})

	// Multi-byte UTF-8 preview must not split runes.
	long := strings.Repeat("✨", 120)
	got := bodyPreviewTruncation.Apply(long, 100)
	if !utf8.ValidString(got) {
		t.Fatalf("truncatePreviewUTF8 produced invalid UTF-8")
	}
	if !strings.HasSuffix(got, "...") {
		t.Fatalf("expected ellipsis suffix, got %q", got)
	}
	if utf8.RuneCountInString(strings.TrimSuffix(got, "...")) != 100 {
		t.Fatalf("expected 100 runes before ellipsis, got %d", utf8.RuneCountInString(strings.TrimSuffix(got, "...")))
	}
}
