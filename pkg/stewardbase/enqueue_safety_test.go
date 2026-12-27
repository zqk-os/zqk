package stewardbase

import (
	"context"
	"errors"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/strutil"
)

func TestTruncateUTF8Bytes_PreservesValidUTF8(t *testing.T) {
	t.Parallel()

	if got := strutil.CutUTF8Bytes("hello", 0); got != "" {
		t.Fatalf("expected empty string for maxBytes=0, got %q", got)
	}
	if got := strutil.CutUTF8Bytes("hello", -5); got != "" {
		t.Fatalf("expected empty string for maxBytes<0, got %q", got)
	}

	// Build a string of 4-byte emoji runes that exceeds StewardEnqueueDetailMaxBytes
	// and also test a cut right in the middle of a 3-byte rune (510 ASCII + 3-byte '€').
	s := strings.Repeat("a", StewardEnqueueDetailMaxBytes-2) + "€€"
	got := strutil.CutUTF8Bytes(s, StewardEnqueueDetailMaxBytes)
	if !utf8.ValidString(got) {
		t.Fatalf("truncated string is not valid UTF-8: %q", got)
	}
	if len(got) > StewardEnqueueDetailMaxBytes {
		t.Fatalf("expected len <= %d, got %d", StewardEnqueueDetailMaxBytes, len(got))
	}
	if len(got) != StewardEnqueueDetailMaxBytes-2 {
		t.Fatalf("expected clean cut before multi-byte rune at %d, got %d", StewardEnqueueDetailMaxBytes-2, len(got))
	}
}

func TestEnqueueStewardMaintenance_UTF8TruncationAndGuards(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()

	// Canceled context must fail closed before writing.
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	err := EnqueueStewardMaintenance(canceledCtx, tmpDir, datacell.ProfileCASEntity, datacell.MaintenanceOp{Name: "vacuum"}, nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}

	// Whitespace-only project root must fail closed.
	if err := AppendStewardEnqueueRecord("   \t\n ", map[string]any{"op": "vacuum"}); err == nil {
		t.Fatal("expected error for whitespace-only project root")
	}

	// Nil record must fail closed.
	if err := AppendStewardEnqueueRecord(tmpDir, nil); err == nil {
		t.Fatal("expected error for nil record")
	}

	// Multi-byte UTF-8 detail exceeding StewardEnqueueDetailMaxBytes must remain valid UTF-8 on disk.
	detail := strings.Repeat("x", StewardEnqueueDetailMaxBytes-1) + "🚀tail"
	if err := EnqueueStewardMaintenance(context.Background(), tmpDir, datacell.ProfileCASEntity, datacell.MaintenanceOp{
		Name:   "compact",
		Detail: detail,
	}, nil); err != nil {
		t.Fatalf("unexpected error enqueuing UTF-8 detail: %v", err)
	}

	lines := readQueueLines(t, stewardQueueFilePath(tmpDir))
	if len(lines) != 1 {
		t.Fatalf("expected 1 queue line, got %d", len(lines))
	}
	gotDetail, _ := lines[0]["detail"].(string)
	if !utf8.ValidString(gotDetail) {
		t.Fatalf("persisted detail is not valid UTF-8: %q", gotDetail)
	}
	if len(gotDetail) > StewardEnqueueDetailMaxBytes {
		t.Fatalf("expected persisted detail len <= %d, got %d", StewardEnqueueDetailMaxBytes, len(gotDetail))
	}
	if gotDetail != strings.Repeat("x", StewardEnqueueDetailMaxBytes-1) {
		t.Fatalf("unexpected truncated detail: len=%d", len(gotDetail))
	}
}
