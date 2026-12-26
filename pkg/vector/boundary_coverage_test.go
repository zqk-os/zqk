package vector

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/events"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestCollectProjectSignals_BlankMissingAndRelFallback(t *testing.T) {
	t.Parallel()

	// Blank project root returns empty signals.
	blankSig := collectProjectSignals("   ")
	if blankSig.hasAnyProjectContent() {
		t.Fatalf("expected blank project root to have no content, got %+v", blankSig)
	}

	// Missing directory exercises filepath.WalkDir error callback path without panicking.
	missingSig := collectProjectSignals(filepath.Join(t.TempDir(), "does-not-exist"))
	if missingSig.hasAnyProjectContent() {
		t.Fatalf("expected missing project root to have no content, got %+v", missingSig)
	}

	// Mixed abs/rel inputs exercise filepath.Rel fallback in recordProjectFileSignal.
	var sig projectSignals
	recordProjectFileSignal(&sig, "/abs/project", "rel/README.md", "README.md")
	if !sig.hasReadme || sig.docFiles == 0 {
		t.Fatalf("expected README signal on Rel fallback, got %+v", sig)
	}
}

func TestDefaultEvaluator_FullSignalMatrixAllDimensions(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	wfDir := filepath.Join(root, ".github", "workflows")
	if err := fileutil.MkdirAll(wfDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir workflows: %v", err)
	}
	files := map[string]string{
		filepath.Join(".github", "workflows", "ci.yml"): "name: ci\n",
		"SECURITY.md":  "# Security\n",
		"AGENTS.md":    "# Agents\n",
		"README.md":    "# Readme\n",
		"LICENSE":      "Apache License 2.0\n",
		".gitignore":   "bin/\n",
		"go.mod":       "module example.com/full\n",
		"go.sum":       "",
		"main.go":      "package main\nfunc main() {}\n",
		"main_test.go": "package main\nimport \"testing\"\nfunc TestM(t *testing.T) {}\n",
	}
	for rel, content := range files {
		if err := fileutil.WriteFile(filepath.Join(root, rel), []byte(content), paths.FilePerm644); err != nil {
			t.Fatalf("write %s: %v", rel, err)
		}
	}

	dims := []Dimension{
		DimensionSecurity,
		DimensionGovernance,
		DimensionReliability,
		DimensionCapability,
		DimensionReadability,
		DimensionEfficiency,
		DimensionPortability,
		DimensionCustom,
	}
	for _, dim := range dims {
		vec := &Vector{ID: "VEC-FULL-" + strings.ToUpper(string(dim)), Dimension: dim, Threshold: 0.5}
		res, err := DefaultEvaluator(context.Background(), root, vec)
		if err != nil {
			t.Fatalf("DefaultEvaluator(%s) error: %v", dim, err)
		}
		if res.Score <= 0.5 || res.Breached {
			t.Errorf("expected %s to pass with high score on full project, got score=%.2f breached=%v", dim, res.Score, res.Breached)
		}
	}
}

func TestRegistry_EvaluateAndByIDErrorBoundaries(t *testing.T) {
	t.Parallel()

	evalBoom := errors.New("evaluator unavailable")

	t.Run("evaluate_skips_nil_and_propagates_evaluator_error", func(t *testing.T) {
		reg := NewRegistry(t.TempDir(), events.NewTopicBus(8))
		reg.vectors["VEC-NIL-SLOT"] = nil
		reg.evaluator = func(_ context.Context, _ string, _ *Vector) (EvaluationResult, error) {
			return EvaluationResult{}, evalBoom
		}
		_, err := reg.Evaluate(context.Background(), true)
		if !errors.Is(err, evalBoom) {
			t.Fatalf("expected evaluator error %v, got %v", evalBoom, err)
		}
	})

	t.Run("evaluate_by_id_nil_slot_and_evaluator_error", func(t *testing.T) {
		reg := NewRegistry(t.TempDir(), events.NewTopicBus(8))
		reg.vectors["VEC-NIL-ONLY"] = nil
		if _, err := reg.EvaluateByID(context.Background(), "VEC-NIL-ONLY"); err == nil {
			t.Fatal("expected not-found error for nil vector slot")
		}

		reg.evaluator = func(_ context.Context, _ string, _ *Vector) (EvaluationResult, error) {
			return EvaluationResult{}, evalBoom
		}
		_, err := reg.EvaluateByID(context.Background(), "VEC-SECURITY")
		if !errors.Is(err, evalBoom) {
			t.Fatalf("expected evaluator error %v, got %v", evalBoom, err)
		}
	})
}

func TestRegistry_SteerAndSaveErrorBoundaries(t *testing.T) {
	t.Parallel()

	ctx := context.Background()

	t.Run("steer_unknown_and_all_delta_fields", func(t *testing.T) {
		reg := NewRegistry(t.TempDir(), events.NewTopicBus(8))
		if _, err := reg.Steer(ctx, VectorSteerDelta{VectorID: "VEC-MISSING"}); err == nil {
			t.Fatal("expected error steering unknown vector")
		}

		newWeight := 0.42
		rankDelta := -10
		newThreshold := 0.77
		steered, err := reg.Steer(ctx, VectorSteerDelta{
			VectorID:     "VEC-SECURITY",
			NewWeight:    &newWeight,
			RankDelta:    &rankDelta,
			NewThreshold: &newThreshold,
			Reason:       "full delta coverage",
		})
		if err != nil {
			t.Fatalf("Steer failed: %v", err)
		}
		if steered.Weight != 0.42 || steered.PriorityRank != 85 || steered.Threshold != 0.77 {
			t.Fatalf("unexpected steered vector: %+v", steered)
		}
	})

	t.Run("save_mkdir_failure_and_saveBestEffort_error_path", func(t *testing.T) {
		root := t.TempDir()
		blocker := filepath.Join(root, paths.ProjectDataDir)
		if err := fileutil.WriteFile(blocker, []byte("file-blocks-dir"), paths.FilePerm644); err != nil {
			t.Fatalf("write blocker: %v", err)
		}

		reg := NewRegistry(root, events.NewTopicBus(8))
		if err := reg.Save(); err == nil {
			t.Fatal("expected Save error when .zqk path is a regular file")
		}
		// EvaluateByID calls saveBestEffort() which must swallow and log the Save error without failing evaluation.
		if _, err := reg.EvaluateByID(ctx, "VEC-SECURITY"); err != nil {
			t.Fatalf("expected EvaluateByID to succeed despite best-effort save error, got: %v", err)
		}
	})

	t.Run("save_marshal_error_unserializable_metadata", func(t *testing.T) {
		reg := NewRegistry(t.TempDir(), events.NewTopicBus(8))
		reg.vectors["VEC-SECURITY"].Metadata = map[string]any{"bad": func() {}}
		if err := reg.Save(); err == nil {
			t.Fatal("expected Save json.MarshalIndent error for unserializable metadata")
		}
	})
}
