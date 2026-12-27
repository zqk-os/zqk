package golang

import (
	"context"
	"strings"
	"testing"
	"unicode/utf8"
)

// nilContext is a nil context for calls that intentionally pass or clear a nil context.
var nilContext context.Context

func TestTruncateFeedback_UTF8Safe(t *testing.T) {
	t.Parallel()

	multiByte := strings.Repeat("🚀", gateFeedbackLimit+50)
	got := gateFeedbackTruncation.Apply(multiByte, gateFeedbackLimit)
	if !utf8.ValidString(got) {
		t.Fatal("truncated feedback must remain valid UTF-8")
	}
	if !strings.HasSuffix(got, "\n… (output truncated)") {
		t.Fatalf("expected truncation suffix, got tail %q", got[len(got)-30:])
	}
}

func TestRunGoTool_NilContextDoesNotPanic(t *testing.T) {
	t.Parallel()

	// Passing nil ctx with a nonexistent dir must return a clean failure, not panic.
	_, ok := runGoTool(nilContext, t.TempDir(), "version")
	if !ok {
		t.Fatal("expected go version with nil ctx to succeed")
	}
}
