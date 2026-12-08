package screencap

import (
	"context"
	"testing"
)

type noopRunner struct {
	called bool
}

func (n *noopRunner) Run(_ context.Context, _ string, _ ...string) error {
	n.called = true
	return nil
}

func TestMacCapturer_ValidatesArgsAndDefaultsNilRunner(t *testing.T) {
	t.Parallel()

	// Nil runner must default safely without panicking on construction.
	def := NewMacCapturerWithRunner(nil)
	if def.runner == nil {
		t.Fatal("expected NewMacCapturerWithRunner(nil) to install default runner")
	}

	r := &noopRunner{}
	c := NewMacCapturerWithRunner(r)
	ctx := context.Background()

	// Leading-dash output path (flag injection) and blank/null paths must be rejected.
	for _, badPath := range []string{"", "   ", "-t", "-o/tmp/x.png", "out\x00.png"} {
		if err := c.CaptureScreen(ctx, badPath); err == nil {
			t.Errorf("CaptureScreen(%q) expected error, got nil", badPath)
		}
		if err := c.CaptureWindow(ctx, "1234", badPath); err == nil {
			t.Errorf("CaptureWindow(%q) expected error, got nil", badPath)
		}
		if err := c.CaptureRegion(ctx, 0, 0, 100, 100, badPath); err == nil {
			t.Errorf("CaptureRegion(%q) expected error, got nil", badPath)
		}
	}

	// Negative region dimensions must be rejected.
	if err := c.CaptureRegion(ctx, 0, 0, -1, 100, "out.png"); err == nil {
		t.Error("CaptureRegion(width=-1) expected error, got nil")
	}
	if err := c.CaptureRegion(ctx, 0, 0, 100, -5, "out.png"); err == nil {
		t.Error("CaptureRegion(height=-5) expected error, got nil")
	}
	if r.called {
		t.Fatal("runner must not be invoked for invalid arguments")
	}
}

func TestTerminalAutomator_TypeCommandAndCaptureNilCapturerAndAlreadyBufferedOutput(t *testing.T) {
	t.Parallel()

	auto, err := NewTerminalAutomator(nil, "cat")
	if err != nil {
		t.Fatalf("NewTerminalAutomator: %v", err)
	}
	if err := auto.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer func() { _ = auto.Close() }()

	// Nil capturer must not panic in TypeCommandAndCapture.
	if err := auto.TypeCommandAndCapture(context.Background(), "hello-buffered", "out.png"); err != nil {
		t.Fatalf("TypeCommandAndCapture with nil capturer: %v", err)
	}
	if err := auto.WaitForOutput(context.Background(), "hello-buffered"); err != nil {
		t.Fatalf("first WaitForOutput: %v", err)
	}
	// Second WaitForOutput for already-buffered text must return immediately without blocking.
	if err := auto.WaitForOutput(context.Background(), "hello-buffered"); err != nil {
		t.Fatalf("second WaitForOutput for already-seen text: %v", err)
	}
}
