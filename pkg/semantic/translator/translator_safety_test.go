package translator

import (
	"errors"
	"sync"
	"testing"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
)

func TestTranslator_ConcurrencyNilAndMapClone(t *testing.T) {
	t.Run("nil translator and empty format rejected", func(t *testing.T) {
		eng := NewEngine(nil)
		if err := eng.RegisterTranslator(nil); !errors.Is(err, ErrNilTranslator) {
			t.Fatalf("expected ErrNilTranslator, got %v", err)
		}
		empty := NewManifestTranslator(TranslationManifest{SourceFormat: "   ", TargetClass: "Goal"})
		if err := eng.RegisterTranslator(empty); !errors.Is(err, ErrEmptyFormat) {
			t.Fatalf("expected ErrEmptyFormat, got %v", err)
		}
	})

	t.Run("nil ontology manager fails closed", func(t *testing.T) {
		eng := NewEngine(nil)
		tr := NewManifestTranslator(TranslationManifest{
			SourceFormat: "json-v1",
			TargetClass:  "Goal",
			Mappings:     map[string]string{"ext_title": "title"},
		})
		if err := eng.RegisterTranslator(tr); err != nil {
			t.Fatalf("RegisterTranslator failed: %v", err)
		}
		if _, err := eng.TranslateAndValidate("json-v1", "Goal", []byte(`{"ext_title":"hi"}`)); !errors.Is(err, ErrNilOntologyMgr) {
			t.Fatalf("expected ErrNilOntologyMgr, got %v", err)
		}
	})

	t.Run("NewManifestTranslator clones mappings map", func(t *testing.T) {
		m := map[string]string{"ext": "int"}
		tr := NewManifestTranslator(TranslationManifest{
			SourceFormat: "fmt",
			TargetClass:  "Goal",
			Mappings:     m,
		})
		m["ext"] = "mutated"
		m["extra"] = "injected"

		out, err := tr.TranslateToInternal("Goal", []byte(`{"ext":"val","extra":"bad"}`))
		if err != nil {
			t.Fatalf("TranslateToInternal failed: %v", err)
		}
		if out["int"] != "val" {
			t.Fatalf("expected cloned mapping int=val, got %v", out)
		}
		if _, exists := out["injected"]; exists {
			t.Fatalf("caller map mutation leaked into translator: %v", out)
		}
	})

	t.Run("nil ManifestDrivenTranslator receiver safe", func(t *testing.T) {
		var nilTr *ManifestDrivenTranslator
		if got := nilTr.SupportedFormat(); got != "" {
			t.Fatalf("expected empty format, got %q", got)
		}
		if _, err := nilTr.TranslateToInternal("Goal", []byte(`{}`)); !errors.Is(err, ErrManifestMismatch) {
			t.Fatalf("expected ErrManifestMismatch, got %v", err)
		}
		if _, err := nilTr.TranslateToExternal("Goal", map[string]any{}); !errors.Is(err, ErrManifestMismatch) {
			t.Fatalf("expected ErrManifestMismatch, got %v", err)
		}
	})

	t.Run("concurrent RegisterTranslator and GetTranslator race-free", func(t *testing.T) {
		eng := NewEngine(nil)
		var wg sync.WaitGroup
		for i := 0; i < 8; i++ {
			wg.Add(1)
			goroutinelabels.NewGoroutine("translator_test", "concurrent_reg_get").StartSimple(func() {
				defer wg.Done()
				tr := NewManifestTranslator(TranslationManifest{
					SourceFormat: "concurrent-fmt",
					TargetClass:  "Goal",
				})
				for j := 0; j < 25; j++ {
					_ = eng.RegisterTranslator(tr)
					_, _ = eng.GetTranslator("concurrent-fmt")
				}
			})
		}
		wg.Wait()
	})
}
