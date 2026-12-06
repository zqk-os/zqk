package macos

import (
	"context"
	"errors"
	"os/exec"
	"strings"
	"testing"
)

func TestAppleScriptQuoted_PreventsBackslashAndNewlineInjection(t *testing.T) {
	t.Parallel()

	// Classic breakout payload: trailing backslash before quote + newline + shell execution.
	payload := `Cursor\"` + "\n" + `do shell script "id"` + "\r\x00"
	quoted := appleScriptQuoted(payload)

	if strings.ContainsAny(quoted, "\r\n\x00") {
		t.Fatalf("appleScriptQuoted must not contain raw control characters: %q", quoted)
	}
	// Backslash must be escaped before quote so the literal cannot terminate early.
	want := `"Cursor\\\"\ndo shell script \"id\"\r"`
	if quoted != want {
		t.Fatalf("appleScriptQuoted mismatch:\ngot:  %s\nwant: %s", quoted, want)
	}
}

func TestClipboardPasteAdapter_RejectsControlCharsNilAndCanceledCtx(t *testing.T) {
	t.Parallel()

	// Nil adapter must fail closed instead of panicking.
	var nilAdapter *ClipboardPasteAdapter
	if err := nilAdapter.Deliver(context.Background(), "hi", "1", nil); err == nil {
		t.Fatal("expected error for nil ClipboardPasteAdapter")
	}

	called := false
	stubFactory := func(ctx context.Context, name string, arg ...string) *exec.Cmd {
		called = true
		return stubCmd(ctx, name, arg...)
	}

	// Canceled context must fail closed before invoking pbcopy/osascript.
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	adapter := &ClipboardPasteAdapter{NewCommand: stubFactory}
	if err := adapter.Deliver(canceledCtx, "hi", "1", nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
	if called {
		t.Fatal("expected no command invocation on canceled context")
	}

	// Control characters in target_app must be rejected before invoking pbcopy/osascript.
	for _, badTarget := range []string{"Cursor\ndo shell script \"id\"", "Cursor\rfoo", "Cursor\x00"} {
		err := adapter.Deliver(context.Background(), "hi", "1", map[string]string{
			RenderDetailTargetApp: badTarget,
		})
		if err == nil {
			t.Fatalf("expected error for malicious target_app %q", badTarget)
		}
		if called {
			t.Fatalf("expected no command invocation for malicious target_app %q", badTarget)
		}
	}
}
