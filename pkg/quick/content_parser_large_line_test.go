package quick

import (
	"strings"
	"testing"
)

func TestParseMarkdownOrText_LargeLinesOver64KiB(t *testing.T) {
	t.Parallel()

	longLine := strings.Repeat("a", 80*1024) // exceeds bufio.MaxScanTokenSize (64 KiB)
	tailLine := "final trailing line"
	input := "# Large Document Title\r\n" + longLine + "\r\n" + tailLine

	parsed := ParseMarkdownOrText(input)
	if parsed.Title != "Large Document Title" {
		t.Fatalf("expected title %q, got %q", "Large Document Title", parsed.Title)
	}
	wantBody := longLine + "\n" + tailLine
	if parsed.Body != wantBody {
		t.Fatalf("body truncated or corrupted: got len=%d, want len=%d", len(parsed.Body), len(wantBody))
	}
}
