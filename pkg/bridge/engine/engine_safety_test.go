package engine

import (
	"context"
	"sync"
	"testing"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
)

// nilContext is a nil context for calls that intentionally pass or clear a nil context.
var nilContext context.Context

type stubTranslator struct{}

func (s stubTranslator) GetSupportedFormats() []string { return []string{"json"} }

func (s stubTranslator) Translate(ctx context.Context, input []byte) (map[string]any, error) {
	return map[string]any{"ok": ctx != nil, "len": len(input)}, nil
}

func TestTranslationEngine_NilAndZeroValueSafety(t *testing.T) {
	var nilEngine *TranslationEngine
	nilEngine.RegisterTranslator("json", stubTranslator{})
	if _, err := nilEngine.Translate(context.Background(), "json", nil); err == nil {
		t.Fatalf("expected error from nil TranslationEngine.Translate")
	}

	var zeroEngine TranslationEngine
	zeroEngine.RegisterTranslator("json", nil)
	zeroEngine.RegisterTranslator("   ", stubTranslator{})
	if _, err := zeroEngine.Translate(context.Background(), "json", nil); err == nil {
		t.Fatalf("expected error when nil translator was ignored")
	}

	zeroEngine.RegisterTranslator(" json ", stubTranslator{})
	// Passing nil context should normalize to context.Background without panicking.
	res, err := zeroEngine.Translate(nilContext, "json", []byte("abc"))
	if err != nil {
		t.Fatalf("zero-value engine Translate failed: %v", err)
	}
	if res["ok"] != true || res["len"] != 3 {
		t.Fatalf("unexpected translate result: %#v", res)
	}
}

func TestTranslationEngine_ConcurrentRegisterAndTranslate(t *testing.T) {
	e := NewTranslationEngine()
	e.RegisterTranslator("json", stubTranslator{})

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(2)
		goroutinelabels.NewGoroutine("bridge_engine_test", "register").StartSimple(func() {
			defer wg.Done()
			for j := 0; j < 25; j++ {
				e.RegisterTranslator("json", stubTranslator{})
			}
		})
		goroutinelabels.NewGoroutine("bridge_engine_test", "translate").StartSimple(func() {
			defer wg.Done()
			for j := 0; j < 25; j++ {
				if _, err := e.Translate(context.Background(), "json", []byte("x")); err != nil {
					t.Errorf("concurrent Translate failed: %v", err)
				}
			}
		})
	}
	wg.Wait()
}
