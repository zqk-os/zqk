package vector

import (
	"context"
	"math"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestRegistryEvaluateAndSteerConcurrentNoRace(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	reg := NewRegistry(root, nil)
	reg.evaluator = func(_ context.Context, _ string, vec *Vector) (EvaluationResult, error) {
		return EvaluationResult{
			VectorID:    vec.ID,
			Score:       vec.Weight,
			Status:      "healthy",
			EvaluatedAt: time.Now().UTC(),
		}, nil
	}

	var wg sync.WaitGroup
	wg.Add(2)
	goroutinelabels.NewGoroutine("pkg/vector", "test-vector-evaluate").Start(func() error {
		defer wg.Done()
		for range 20 {
			if _, err := reg.Evaluate(context.Background(), true); err != nil {
				t.Errorf("Evaluate failed: %v", err)
				return nil
			}
		}
		return nil
	})
	goroutinelabels.NewGoroutine("pkg/vector", "test-vector-steer").Start(func() error {
		defer wg.Done()
		for i := range 20 {
			w := 0.50 + float64(i%5)*0.05
			got, err := reg.Steer(context.Background(), VectorSteerDelta{
				VectorID:  "VEC-SECURITY",
				NewWeight: &w,
			})
			if err != nil {
				t.Errorf("Steer failed: %v", err)
				return nil
			}
			// Mutating caller copy must not race with internal state.
			got.Weight = 0.01
		}
		return nil
	})
	wg.Wait()
}

func TestRegistrySteerRejectsNonFiniteAndReturnsCopy(t *testing.T) {
	t.Parallel()
	reg := NewRegistry(t.TempDir(), nil)

	badVals := []float64{math.NaN(), math.Inf(1), math.Inf(-1)}
	for _, bad := range badVals {
		v := bad
		if _, err := reg.Steer(context.Background(), VectorSteerDelta{
			VectorID:    "VEC-SECURITY",
			WeightDelta: &v,
		}); err == nil {
			t.Fatalf("expected error for non-finite WeightDelta=%v", bad)
		}
		if _, err := reg.Steer(context.Background(), VectorSteerDelta{
			VectorID:  "VEC-SECURITY",
			NewWeight: &v,
		}); err == nil {
			t.Fatalf("expected error for non-finite NewWeight=%v", bad)
		}
		if _, err := reg.Steer(context.Background(), VectorSteerDelta{
			VectorID:     "VEC-SECURITY",
			NewThreshold: &v,
		}); err == nil {
			t.Fatalf("expected error for non-finite NewThreshold=%v", bad)
		}
	}

	w := 0.77
	got, err := reg.Steer(context.Background(), VectorSteerDelta{
		VectorID:  "VEC-SECURITY",
		NewWeight: &w,
	})
	if err != nil {
		t.Fatalf("Steer failed: %v", err)
	}
	got.Weight = 0.01

	stored, ok := reg.Get("VEC-SECURITY")
	if !ok {
		t.Fatal("expected VEC-SECURITY to exist")
	}
	if stored.Weight != 0.77 {
		t.Fatalf("caller mutation leaked into registry: got weight %v, want 0.77", stored.Weight)
	}
}

func TestRegistryLoadSkipsNullEntriesAndNilGuards(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	reg := NewRegistry(root, nil)

	path := reg.RegistryPath()
	if err := fileutil.MkdirAll(filepath.Dir(path), paths.DirPerm755); err != nil {
		t.Fatalf("MkdirAll failed: %v", err)
	}
	payload := []byte(`{"VEC-NULL": null, "VEC-SECURITY": {"id":"VEC-SECURITY","dimension":"security","priority_rank":95,"weight":0.88,"threshold":0.80,"status":"healthy"}}`)
	if err := fileutil.WriteFile(path, payload, paths.FilePerm644); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}

	if err := reg.Load(); err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if _, ok := reg.Get("VEC-NULL"); ok {
		t.Fatal("expected null JSON entry VEC-NULL to be skipped")
	}
	if list := reg.List(false); len(list) == 0 {
		t.Fatal("expected non-empty vector list")
	}

	var nilReg *Registry
	if _, ok := nilReg.Get("VEC-SECURITY"); ok {
		t.Fatal("expected nil registry Get to return false")
	}
	if list := nilReg.List(false); list != nil {
		t.Fatalf("expected nil registry List to return nil, got %v", list)
	}
	if _, err := nilReg.Evaluate(context.Background(), true); err == nil {
		t.Fatal("expected nil registry Evaluate error")
	}
	if _, err := nilReg.Steer(context.Background(), VectorSteerDelta{VectorID: "VEC-SECURITY"}); err == nil {
		t.Fatal("expected nil registry Steer error")
	}
	if err := nilReg.Save(); err == nil {
		t.Fatal("expected nil registry Save error")
	}
	if err := nilReg.Load(); err == nil {
		t.Fatal("expected nil registry Load error")
	}

	reg.evaluator = nil
	if _, err := reg.Evaluate(context.Background(), true); err == nil {
		t.Fatal("expected nil evaluator error")
	}
}
