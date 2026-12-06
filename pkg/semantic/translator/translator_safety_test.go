package translator

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
)

func TestEngine_ConcurrentRegisterAndGetRaceFree(t *testing.T) {
	t.Parallel()

	eng := NewEngine(nil)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		worker := i
		wg.Add(1)
		goroutinelabels.NewGoroutine("test", fmt.Sprintf("translator-worker-%d", worker)).StartSimple(func() {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				fmtName := fmt.Sprintf("fmt_%d_%d", worker, j)
				tr := NewManifestTranslator(TranslationManifest{
					SourceFormat: fmtName,
					TargetClass:  "task",
					Mappings:     map[string]string{"src": "dst"},
				})
				if err := eng.RegisterTranslator(tr); err != nil {
					t.Errorf("RegisterTranslator failed: %v", err)
					return
				}
				if _, err := eng.GetTranslator(fmtName); err != nil {
					t.Errorf("GetTranslator(%s) failed: %v", fmtName, err)
					return
				}
			}
		})
	}
	wg.Wait()
}

func TestEngineAndManifest_NilAndCloneGuards(t *testing.T) {
	t.Parallel()

	eng := NewEngine(nil)
	if err := eng.RegisterTranslator(nil); !errors.Is(err, ErrNilTranslator) {
		t.Fatalf("expected ErrNilTranslator, got %v", err)
	}

	blankTr := NewManifestTranslator(TranslationManifest{SourceFormat: "   ", TargetClass: "task"})
	if err := eng.RegisterTranslator(blankTr); !errors.Is(err, ErrEmptyFormat) {
		t.Fatalf("expected ErrEmptyFormat, got %v", err)
	}

	// Nil ontology manager must fail closed instead of panicking.
	mappings := map[string]string{"ext_id": "id"}
	tr := NewManifestTranslator(TranslationManifest{
		SourceFormat: "json_v1",
		TargetClass:  "task",
		Mappings:     mappings,
	})
	// Mutating caller's mappings map after construction must not affect translator.
	mappings["ext_id"] = "mutated_key"

	if err := eng.RegisterTranslator(tr); err != nil {
		t.Fatalf("RegisterTranslator failed: %v", err)
	}
	if _, err := eng.TranslateAndValidate("json_v1", "task", []byte(`{"ext_id":"1"}`)); !errors.Is(err, ErrNilOntologyMgr) {
		t.Fatalf("expected ErrNilOntologyMgr, got %v", err)
	}

	got, err := tr.TranslateToInternal("task", []byte(`{"ext_id":"42"}`))
	if err != nil {
		t.Fatalf("TranslateToInternal failed: %v", err)
	}
	if got["id"] != "42" {
		t.Fatalf("expected cloned mapping to preserve 'id' key, got %+v", got)
	}

	// Nil ManifestDrivenTranslator receiver must fail closed.
	var nilManifest *ManifestDrivenTranslator
	if nilManifest.SupportedFormat() != "" {
		t.Fatal("expected empty SupportedFormat on nil ManifestDrivenTranslator")
	}
	if _, err := nilManifest.TranslateToInternal("task", []byte(`{}`)); !errors.Is(err, ErrManifestMismatch) {
		t.Fatalf("expected ErrManifestMismatch on nil TranslateToInternal, got %v", err)
	}
	if _, err := nilManifest.TranslateToExternal("task", map[string]any{}); !errors.Is(err, ErrManifestMismatch) {
		t.Fatalf("expected ErrManifestMismatch on nil TranslateToExternal, got %v", err)
	}
}
