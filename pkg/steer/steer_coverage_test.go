package steer

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/events"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/vector"
)

func TestParseIntent_ModerateFallbackAndExtraDimensions(t *testing.T) {
	// Moderate keyword sets intensity=1.0 and ambiguous domain defaults to reliability.
	ambiguous := ParseIntent("moderately tune general behavior")
	if ambiguous.Intensity != 1.0 {
		t.Fatalf("expected moderate intensity 1.0, got %.1f", ambiguous.Intensity)
	}
	if ambiguous.Direction != "boost" {
		t.Fatalf("expected default direction boost, got %q", ambiguous.Direction)
	}
	if len(ambiguous.Dimensions) != 1 || ambiguous.Dimensions[0] != vector.DimensionReliability {
		t.Fatalf("expected fallback DimensionReliability, got %v", ambiguous.Dimensions)
	}

	// Multi-dimension detection (governance, capability, portability).
	multi := ParseIntent("enhance governance compliance, feature capability, and cross-platform portability")
	dimSet := make(map[vector.Dimension]bool, len(multi.Dimensions))
	for _, d := range multi.Dimensions {
		dimSet[d] = true
	}
	for _, want := range []vector.Dimension{
		vector.DimensionGovernance,
		vector.DimensionCapability,
		vector.DimensionPortability,
	} {
		if !dimSet[want] {
			t.Fatalf("expected dimension %q in %v", want, multi.Dimensions)
		}
	}
}

func TestMetabolizer_NilDefaultsStatePathAndReduce(t *testing.T) {
	tempDir := t.TempDir()

	// Nil registry and nil bus fall back cleanly to defaults.
	m := NewMetabolizer(tempDir, nil, nil)
	if m.registry == nil || m.bus == nil {
		t.Fatal("expected NewMetabolizer to initialize default registry and bus")
	}

	// Empty projectRoot resolves via paths.ResolveProjectRoot(".").
	emptyRoot := NewMetabolizer("", m.registry, m.bus)
	if got := emptyRoot.StatePath(); !strings.HasSuffix(got, filepath.Join(".zqk", "steer", "state.json")) {
		t.Fatalf("unexpected StatePath for empty root: %q", got)
	}

	// Reduce direction applies negative weight delta and persists readable state.
	outcome, err := m.Metabolize(context.Background(), "slightly relax docstrings")
	if err != nil {
		t.Fatalf("Metabolize reduce failed: %v", err)
	}
	if outcome.Intent.Direction != "reduce" {
		t.Fatalf("expected direction reduce, got %q", outcome.Intent.Direction)
	}
	if len(outcome.Adjustments) == 0 {
		t.Fatal("expected at least one adjustment for reduce intent")
	}
	if outcome.Adjustments[0].WeightDelta > 0 {
		t.Fatalf("expected non-positive weight delta for reduce, got %v", outcome.Adjustments[0].WeightDelta)
	}

	// LoadState round-trips persisted offsets and intent.
	loaded, err := m.LoadState()
	if err != nil {
		t.Fatalf("LoadState failed: %v", err)
	}
	if loaded.LastIntent != "slightly relax docstrings" {
		t.Fatalf("expected LastIntent to match, got %q", loaded.LastIntent)
	}
	if len(loaded.Adjustments) != len(outcome.Adjustments) {
		t.Fatalf("expected %d adjustments in loaded state, got %d", len(outcome.Adjustments), len(loaded.Adjustments))
	}
}

func TestMetabolizer_LoadStateErrors(t *testing.T) {
	tempDir := t.TempDir()
	bus := events.NewTopicBus(16)
	reg := vector.NewRegistry(tempDir, bus)
	m := NewMetabolizer(tempDir, reg, bus)

	// Missing state file returns error.
	if _, err := m.LoadState(); err == nil {
		t.Fatal("expected error when state.json does not exist")
	}

	// Corrupted JSON state file returns unmarshal error.
	statePath := m.StatePath()
	if err := fileutil.MkdirAll(filepath.Dir(statePath), 0o755); err != nil {
		t.Fatalf("mkdir failed: %v", err)
	}
	if err := fileutil.WriteFile(statePath, []byte("{not valid json"), 0o644); err != nil {
		t.Fatalf("write corrupt state failed: %v", err)
	}
	if _, err := m.LoadState(); err == nil {
		t.Fatal("expected error for corrupted state.json")
	}
}
