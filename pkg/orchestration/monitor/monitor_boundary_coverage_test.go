package monitor

import (
	"context"
	"testing"

	"github.com/zqk-os/zqk/pkg/logging"
)

func TestOmniTicker_RenderBoundaryCases(t *testing.T) {
	t.Run("nil logger returns safely without panic", func(t *testing.T) {
		orig := newTickerEventLogger
		t.Cleanup(func() { newTickerEventLogger = orig })

		called := false
		newTickerEventLogger = func(_ context.Context) *logging.EventLogger {
			called = true
			return nil
		}

		ticker := NewOmniTicker()
		ticker.Render([]string{"agent_alpha", "agent_beta"})
		if !called {
			t.Fatal("expected custom logger factory seam to be invoked")
		}
	})

	t.Run("empty and multiple active agents render cleanly", func(t *testing.T) {
		ticker := NewOmniTicker()
		ticker.Render(nil)
		ticker.Render([]string{})
		ticker.Render([]string{"architect", "engineer", "auditor"})
	})
}

func TestSemanticImpactNarrator_BoundaryInputs(t *testing.T) {
	t.Parallel()

	narrator := NewSemanticImpactNarrator()
	if got := narrator.Narrate(nil); got != "Optimizing storage" {
		t.Fatalf("expected deterministic narration for nil event, got %q", got)
	}
	if got := narrator.Narrate(map[string]any{}); got != "Optimizing storage" {
		t.Fatalf("expected deterministic narration for empty event, got %q", got)
	}
}
