package engine

import (
	"context"
	"fmt"
	"strings"
	"sync"

	"github.com/zqk-os/zqk/pkg/bridge"
)

// TranslationEngine orchestrates schema-to-ontology translation.
type TranslationEngine struct {
	mu          sync.RWMutex
	translators map[string]bridge.SemanticTranslator
}

// NewTranslationEngine creates a new engine.
func NewTranslationEngine() *TranslationEngine {
	return &TranslationEngine{
		translators: make(map[string]bridge.SemanticTranslator),
	}
}

// RegisterTranslator adds a new schema translator to the engine.
func (e *TranslationEngine) RegisterTranslator(format string, t bridge.SemanticTranslator) {
	if e == nil || t == nil {
		return
	}
	key := strings.TrimSpace(format)
	if key == "" {
		return
	}
	e.mu.Lock()
	if e.translators == nil {
		e.translators = make(map[string]bridge.SemanticTranslator)
	}
	e.translators[key] = t
	e.mu.Unlock()
}

// Translate performs the end-to-end translation for a given format and input.
func (e *TranslationEngine) Translate(ctx context.Context, format string, input []byte) (map[string]any, error) {
	if e == nil {
		return nil, fmt.Errorf(ConstNoTranslatorFoundForFormatS, format)
	}
	key := strings.TrimSpace(format)
	e.mu.RLock()
	translator, ok := e.translators[key]
	e.mu.RUnlock()
	if !ok || translator == nil {
		return nil, fmt.Errorf(ConstNoTranslatorFoundForFormatS, format)
	}
	if ctx == nil {
		ctx = context.Background()
	}

	// Translation logic invoked here using the selected translator
	return translator.Translate(ctx, input)
}
