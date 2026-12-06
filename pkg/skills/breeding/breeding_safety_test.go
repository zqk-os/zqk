package breeding

import (
	"context"
	"math"
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/events"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestEngine_BreedSafetyGuards(t *testing.T) {
	t.Parallel()

	var nilEngine *Engine
	if err := nilEngine.Breed(context.Background()); err == nil {
		t.Fatalf("expected error for nil engine")
	}

	noStore := NewEngine(nil, nil, 0.5)
	if err := noStore.Breed(context.Background()); err == nil {
		t.Fatalf("expected error for nil store")
	}

	nanEngine := &Engine{fitnessT: math.NaN()}
	if err := nanEngine.Breed(context.Background()); err == nil {
		t.Fatalf("expected error for NaN threshold")
	}
}

func TestListener_StartSafetyGuards(t *testing.T) {
	t.Parallel()

	var nilListener *Listener
	nilListener.Start(context.Background())

	// Nil router/engine/channel do not panic.
	(&Listener{}).Start(context.Background())

	// Cancelled context returns immediately without subscribing.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	l := NewListener(events.NewRouter(), NewEngine(nil, nil, 0.5))
	l.Start(ctx)
}

func TestLLMSkillMutator_SafetyGuardsAndAtomicWrite(t *testing.T) {
	t.Parallel()

	var nilMutator *LLMSkillMutator
	if _, err := nilMutator.MutateSkill(context.Background(), "/tmp/x", nil); err == nil {
		t.Fatalf("expected error for nil mutator")
	}

	m := NewLLMSkillMutator(nil)
	if _, err := m.MutateSkill(context.Background(), "   ", nil); err == nil {
		t.Fatalf("expected error for blank originalFilePath")
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := m.MutateSkill(ctx, "/tmp/x", nil); err == nil {
		t.Fatalf("expected error for cancelled ctx")
	}

	tmpDir := t.TempDir()
	orig := filepath.Join(tmpDir, "skill.md")
	if err := fileutil.WriteStandardFile(orig, []byte("# Skill\n")); err != nil {
		t.Fatalf("write orig: %v", err)
	}
	mutatedPath, err := m.MutateSkill(context.Background(), orig, []string{"improve clarity"})
	if err != nil {
		t.Fatalf("MutateSkill fallback failed: %v", err)
	}
	if !fileutil.Exists(mutatedPath) {
		t.Fatalf("expected mutated skill file at %s", mutatedPath)
	}
}
