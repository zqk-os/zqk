package vector

import (
	"context"
	"path/filepath"
	"sync"
	"testing"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestRegistry_LoadSkipsNullEntries(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	r := NewRegistry(root, nil)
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
	_ = r.List(true)
}

func TestRegistry_ConcurrentEvaluateAndSteerRaceFree(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	r := NewRegistry(root, nil)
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
			_, _ = r.Evaluate(ctx, true)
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
