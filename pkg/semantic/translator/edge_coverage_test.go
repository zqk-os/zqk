// BLI-1797207355113662000-79a83850 coverage elevation past 90%.
package translator

import (
	"errors"
	"testing"

	"github.com/zqk-os/zqk/pkg/ontology"
)

type stubTranslator struct {
	format string
	err    error
	data   map[string]any
}

func (s stubTranslator) TranslateToInternal(className string, externalData []byte) (map[string]any, error) {
	if s.err != nil {
		return nil, s.err
	}
	if s.data != nil {
		return s.data, nil
	}
	return map[string]any{"ok": true}, nil
}
func (s stubTranslator) TranslateToExternal(className string, internalData map[string]any) ([]byte, error) {
	return []byte("{}"), nil
}
func (s stubTranslator) SupportedFormat() string { return s.format }

type stubOntology struct {
	err error
}

func (s stubOntology) Register(o ontology.Ontology) error { return nil }
func (s stubOntology) ResolveClass(name string) (ontology.Class, error) {
	return ontology.Class{}, errors.New("unresolved")
}
func (s stubOntology) ValidateInstance(className string, data map[string]any) error { return s.err }

func TestEngineNilAndEmptyFormatGuards(t *testing.T) {
	t.Parallel()
	var nilEng *defaultEngine
	if err := nilEng.RegisterTranslator(stubTranslator{format: "x"}); err == nil {
		t.Fatal("nil engine register")
	}
	if _, err := nilEng.GetTranslator("x"); !errors.Is(err, ErrUnsupportedFormat) {
		t.Fatalf("nil get: %v", err)
	}
	if _, err := nilEng.TranslateAndValidate("x", "c", nil); !errors.Is(err, ErrUnsupportedFormat) {
		t.Fatalf("nil translate: %v", err)
	}

	eng := NewEngine(nil).(*defaultEngine)
	if err := eng.RegisterTranslator(nil); !errors.Is(err, ErrNilTranslator) {
		t.Fatalf("nil translator: %v", err)
	}
	if err := eng.RegisterTranslator(stubTranslator{format: "  "}); !errors.Is(err, ErrEmptyFormat) {
		t.Fatalf("empty format: %v", err)
	}
	eng.translators = nil
	if err := eng.RegisterTranslator(stubTranslator{format: "json"}); err != nil {
		t.Fatalf("nil map init: %v", err)
	}
	if _, err := eng.GetTranslator("missing"); !errors.Is(err, ErrUnsupportedFormat) {
		t.Fatalf("missing: %v", err)
	}
	if _, err := eng.TranslateAndValidate("missing", "c", nil); !errors.Is(err, ErrUnsupportedFormat) {
		t.Fatalf("missing translate: %v", err)
	}
	if _, err := eng.TranslateAndValidate("json", "c", nil); !errors.Is(err, ErrNilOntologyMgr) {
		t.Fatalf("nil ontology: %v", err)
	}

	eng2 := NewEngine(stubOntology{err: errors.New("bad")}).(*defaultEngine)
	_ = eng2.RegisterTranslator(stubTranslator{format: "json", err: errors.New("boom")})
	if _, err := eng2.TranslateAndValidate("json", "c", nil); err == nil {
		t.Fatal("translate err")
	}
	_ = eng2.RegisterTranslator(stubTranslator{format: "json"})
	if _, err := eng2.TranslateAndValidate("json", "c", nil); !errors.Is(err, ErrValidationFailed) {
		t.Fatalf("validation: %v", err)
	}
	eng3 := NewEngine(stubOntology{}).(*defaultEngine)
	_ = eng3.RegisterTranslator(stubTranslator{format: "json", data: map[string]any{"a": 1}})
	got, err := eng3.TranslateAndValidate("json", "c", []byte(`{}`))
	if err != nil || got["a"] != 1 {
		t.Fatalf("ok path: %v %v", got, err)
	}
}
