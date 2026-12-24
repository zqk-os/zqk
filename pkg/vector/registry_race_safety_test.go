package vector

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"testing"

	"github.com/zqk-os/zqk/pkg/events"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func newTempTestRegistry(t *testing.T) *Registry {
	t.Helper()
	return NewRegistry(t.TempDir(), nil)
}

func TestRegistry_LoadSkipsNullEntries(t *testing.T) {
	t.Parallel()

	r := newTempTestRegistry(t)
	path := r.RegistryPath()
	if err := fileutil.MkdirAll(filepath.Dir(path), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := fileutil.WriteFile(path, []byte(`{"VEC-NULL": null}`), paths.FilePerm644); err != nil {
		t.Fatalf("write vectors.json: %v", err)
	}
	if err := r.Load(); err != nil {
		t.Fatalf("Load: %v", err)
	}
	if _, ok := r.Get("VEC-NULL"); ok {
		t.Fatal("expected null entry from JSON to be ignored")
	}
	// List and Evaluate must not panic.
	if len(r.List(true)) == 0 {
		t.Fatal("expected seeded vectors from List")
	}
}

func TestRegistry_ConcurrentEvaluateAndSteerRaceFree(t *testing.T) {
	t.Parallel()

	r := newTempTestRegistry(t)
	r.evaluator = func(_ context.Context, _ string, v *Vector) (EvaluationResult, error) {
		// Read multiple fields from v concurrently with Steer.
		return EvaluationResult{
			VectorID: v.ID,
			Score:    v.Weight,
			Status:   "healthy",
		}, nil
	}

	ctx := context.Background()
	var wg sync.WaitGroup
	wg.Add(2)
	goroutinelabels.NewGoroutine("vector_eval_worker", "evaluate vectors").StartSimple(func() {
		defer wg.Done()
		for i := 0; i < 20; i++ {
			if _, err := r.Evaluate(ctx, true); err != nil {
				t.Errorf("concurrent Evaluate failed: %v", err)
			}
		}
	})
	goroutinelabels.NewGoroutine("vector_steer_worker", "steer vector weight").StartSimple(func() {
		defer wg.Done()
		delta := 0.01
		for i := 0; i < 20; i++ {
			steered, err := r.Steer(ctx, VectorSteerDelta{
				VectorID:    "VEC-SECURITY",
				WeightDelta: &delta,
				Reason:      "race test",
			})
			if err == nil && steered != nil {
				// Mutating returned pointer must not race with registry internals.
				steered.Weight = 0.0
			}
		}
	})
	wg.Wait()
}

func TestDefaultEvaluator_CustomDimensionAndSignalVariants(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	workflowDir := filepath.Join(root, ".github", "workflows")
	if err := fileutil.MkdirAll(workflowDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir workflows: %v", err)
	}
	files := map[string]string{
		filepath.Join(".github", "workflows", "ci.yml"): "name: ci\n",
		"SECURITY.md":  "# Security\n",
		".env":         "DEBUG=1\n",
		"Makefile":     "all:\n",
		"only_test.go": "package x\n",
	}
	for rel, content := range files {
		if err := fileutil.WriteFile(filepath.Join(root, rel), []byte(content), paths.FilePerm644); err != nil {
			t.Fatalf("write %s: %v", rel, err)
		}
	}

	customVec := &Vector{ID: "VEC-CUSTOM", Dimension: Dimension("custom"), Threshold: 0.5}
	res, err := DefaultEvaluator(context.Background(), root, customVec)
	if err != nil {
		t.Fatalf("DefaultEvaluator custom: %v", err)
	}
	if res.Score <= 0 {
		t.Fatalf("expected positive score for custom dimension, got %v", res.Score)
	}

	relVec := &Vector{ID: "VEC-REL", Dimension: DimensionReliability, Threshold: 0.5}
	relRes, err := DefaultEvaluator(context.Background(), root, relVec)
	if err != nil {
		t.Fatalf("DefaultEvaluator reliability: %v", err)
	}
	if relRes.Score <= 0.5 {
		t.Fatalf("expected reliability score > 0.5 with test + CI workflow, got %v", relRes.Score)
	}

	// Cover publishVectorEvent error logging path.
	bus := events.NewTopicBus(4)
	bus.Subscribe(EventVectorEvaluated, func(_ context.Context, _ string, _ any) error {
		return errors.New("subscriber boom")
	})
	publishVectorEvent(context.Background(), bus, EventVectorEvaluated, res)
	publishVectorEvent(context.Background(), nil, EventVectorEvaluated, res)
}
