package demo

import (
	"bytes"
	"strings"
	"testing"
)

func TestShowcase_NilAndUnknownStep(t *testing.T) {
	var nilShowcase *Showcase
	if _, err := nilShowcase.Run(); err == nil {
		t.Fatalf("expected error from nil Showcase.Run")
	}

	var buf bytes.Buffer
	sc := NewShowcase(DemoOptions{
		Step:           "bogus-step",
		Speed:          SpeedInstant,
		NonInteractive: true,
		Writer:         &buf,
	})
	if _, err := sc.Run(); err == nil {
		t.Fatalf("expected error for unknown step")
	}
}

func TestShowcase_ZeroValueAndSpeedNormalization(t *testing.T) {
	var buf bytes.Buffer
	sc := &Showcase{
		opts: DemoOptions{
			Step:           "",
			Speed:          "  INSTANT ",
			NonInteractive: true,
		},
		out: &buf,
	}
	report, err := sc.Run()
	if err != nil {
		t.Fatalf("Showcase.Run failed: %v", err)
	}
	if !report.Success || len(report.Scenes) != 4 {
		t.Fatalf("unexpected report: %+v", report)
	}
}

func TestShowcase_SharedScannerPreservesPipedLinesAcrossPauses(t *testing.T) {
	var buf bytes.Buffer
	// 3 pauses (after AST, VDS, Swarm) followed by "star" for the Star scene.
	in := strings.NewReader("\n\n\nstar\n")
	sc := NewShowcase(DemoOptions{
		Step:           StepAll,
		Speed:          SpeedFast,
		NonInteractive: false,
		Writer:         &buf,
		Reader:         in,
	})
	report, err := sc.Run()
	if err != nil {
		t.Fatalf("interactive Showcase.Run failed: %v", err)
	}
	if !report.Starred {
		t.Fatalf("expected shared scanner to preserve 'star' line across pauses")
	}
}
