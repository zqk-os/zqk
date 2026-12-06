package macos

import (
	"context"
	"os/exec"
	"strings"
	"testing"
)

func TestAppleScriptQuoted_BlocksBackslashQuoteBreakout(t *testing.T) {
	// Without escaping backslashes first, `\"` becomes `\\"` which closes the string literal
	// in AppleScript and allows arbitrary command injection.
	payload := `Cursor\" & (do shell script "id") & "`
	quoted := appleScriptQuoted(payload)
	want := `"Cursor\\\" & (do shell script \"id\") & \""`
	if quoted != want {
		t.Fatalf("appleScriptQuoted(%q) = %s, want %s", payload, quoted, want)
	}

	multiline := "Cursor\n" + `do shell script "id"`
	quotedMulti := appleScriptQuoted(multiline)
	if strings.Contains(quotedMulti, "\n") {
		t.Fatalf("expected newline escaped in appleScriptQuoted, got %q", quotedMulti)
	}
}

func TestClipboardPasteAdapter_RejectsControlCharsNilAndCancelledCtx(t *testing.T) {
	var nilAdapter *ClipboardPasteAdapter
	if err := nilAdapter.Deliver(context.Background(), "hi", "m1", nil); err == nil {
		t.Fatal("expected error from nil ClipboardPasteAdapter.Deliver")
	}

	called := false
	adapter := &ClipboardPasteAdapter{
		NewCommand: func(ctx context.Context, name string, arg ...string) *exec.Cmd {
			called = true
			return nil
		},
	}

	// Control characters in target_app must fail closed before invoking pbcopy/osascript.
	if err := adapter.Deliver(context.Background(), "hi", "m1", map[string]string{
		RenderDetailTargetApp: "Cursor\ndo shell script \"id\"",
	}); err == nil {
		t.Fatal("expected error for target_app containing newline")
	}
	if called {
		t.Fatal("expected no command invocation when target_app is rejected")
	}

	cancelCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := adapter.Deliver(cancelCtx, "hi", "m1", nil); err == nil {
		t.Fatal("expected error for cancelled ctx")
	}
}
