// Traceability: core-backlog

package screencap

import (
	"context"
	"fmt"
	"strings"

	"github.com/zqk-os/zqk/pkg/execwrap"
)

// Capturer defines the interface for taking screenshots.
type Capturer interface {
	CaptureWindow(ctx context.Context, windowID string, outputPath string) error
	CaptureRegion(ctx context.Context, x, y, width, height int, outputPath string) error
	CaptureScreen(ctx context.Context, outputPath string) error
}

// CommandRunner abstracts os/exec for testing.
type CommandRunner interface {
	Run(ctx context.Context, name string, args ...string) error
}

type defaultRunner struct{}

func (d *defaultRunner) Run(ctx context.Context, name string, args ...string) error {
	cmd := execwrap.CommandContext(ctx, name, args...)
	return cmd.Run()
}

// MacCapturer implements Capturer for macOS using the native screencapture utility.
type MacCapturer struct {
	runner CommandRunner
}

// NewMacCapturer creates a new MacCapturer using the system command runner.
func NewMacCapturer() *MacCapturer {
	return &MacCapturer{runner: &defaultRunner{}}
}

// NewMacCapturerWithRunner creates a new MacCapturer with a custom runner.
// Passing nil falls back to the default OS command runner.
func NewMacCapturerWithRunner(runner CommandRunner) *MacCapturer {
	if runner == nil {
		runner = &defaultRunner{}
	}
	return &MacCapturer{runner: runner}
}

func validateOutputPath(outputPath string) error {
	trimmed := strings.TrimSpace(outputPath)
	if trimmed == "" || strings.ContainsRune(trimmed, 0) {
		return fmt.Errorf("invalid screencap output path")
	}
	if strings.HasPrefix(trimmed, "-") {
		return fmt.Errorf("screencap output path must not start with '-': %q", outputPath)
	}
	return nil
}

// CaptureWindow captures a specific window by ID.
func (m *MacCapturer) CaptureWindow(ctx context.Context, windowID string, outputPath string) error {
	if err := validateOutputPath(outputPath); err != nil {
		return err
	}
	// -x: do not play sounds
	// -l<windowid>: capture this window id
	return m.runner.Run(ctx, "screencapture", "-x", "-l"+windowID, outputPath)
}

// CaptureRegion captures a specific screen rect.
func (m *MacCapturer) CaptureRegion(ctx context.Context, x, y, width, height int, outputPath string) error {
	if width < 0 || height < 0 {
		return fmt.Errorf("invalid capture region dimensions: %dx%d", width, height)
	}
	if err := validateOutputPath(outputPath); err != nil {
		return err
	}
	// -x: do not play sounds
	// -R<x,y,w,h>: capture screen rect
	rect := fmt.Sprintf("%d,%d,%d,%d", x, y, width, height)
	return m.runner.Run(ctx, "screencapture", "-x", "-R"+rect, outputPath)
}

// CaptureScreen captures the entire screen.
func (m *MacCapturer) CaptureScreen(ctx context.Context, outputPath string) error {
	if err := validateOutputPath(outputPath); err != nil {
		return err
	}
	// -x: do not play sounds
	return m.runner.Run(ctx, "screencapture", "-x", outputPath)
}
