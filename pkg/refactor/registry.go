package refactor

import (
	"context"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/zqk-os/zqk/pkg/strutil"
)

const (
	dotPrefix = "."
)

// Refactorer defines the language-agnostic contract for planning AST-backed code mutations.
type Refactorer interface {
	PlanRename(ctx context.Context, req RenameRequest) (*Plan, error)
	PlanMove(ctx context.Context, req MoveRequest) (*Plan, error)
	PlanEdit(ctx context.Context, req EditRequest) (*Plan, error)
}

// ImpactAnalyzer defines the language-agnostic contract for symbol blast-radius analysis.
type ImpactAnalyzer interface {
	AnalyzeImpact(ctx context.Context, req ImpactRequest) (*ImpactResult, error)
}

// LanguageProvider combines refactor planning and impact analysis for a specific language.
// Future providers (TypeScript, Python, Rust) implement this interface and register without
// modifying callers.
type LanguageProvider interface {
	Language() string
	Extensions() []string
	Refactorer
	ImpactAnalyzer
}

// Registry is a thread-safe registry mapping canonical languages and file extensions
// to LanguageProvider implementations.
type Registry struct {
	mu          sync.RWMutex
	byLanguage  map[string]LanguageProvider
	byExtension map[string]LanguageProvider
}

// NewRegistry creates an empty provider registry.
func NewRegistry() *Registry {
	return &Registry{
		byLanguage:  make(map[string]LanguageProvider),
		byExtension: make(map[string]LanguageProvider),
	}
}

// Register binds provider by its canonical language identifier and declared file extensions.
func (r *Registry) Register(provider LanguageProvider) error {
	if r == nil {
		return &RefactorError{
			Kind:    KindInternalInvariant,
			Code:    CodeUnsupportedLanguage,
			Message: "cannot register provider on nil registry",
		}
	}
	if provider == nil {
		return &RefactorError{
			Kind:    KindInternalInvariant,
			Code:    CodeUnsupportedLanguage,
			Message: "language provider cannot be nil",
		}
	}
	lang := normalizeLanguage(provider.Language())
	if err := strutil.ErrorOnBlank(lang, "language provider must declare a non-blank language"); err != nil {
		return &RefactorError{
			Kind:    KindInternalInvariant,
			Code:    CodeUnsupportedLanguage,
			Message: err.Error(),
		}
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	r.byLanguage[lang] = provider
	for _, rawExt := range provider.Extensions() {
		if norm := normalizeExt(rawExt); norm != "" {
			r.byExtension[norm] = provider
		}
	}
	return nil
}

// Provider returns the provider registered for the given canonical language name.
func (r *Registry) Provider(language string) (LanguageProvider, bool) {
	if r == nil {
		return nil, false
	}
	lang := normalizeLanguage(language)
	if lang == "" {
		return nil, false
	}
	r.mu.RLock()
	p, ok := r.byLanguage[lang]
	r.mu.RUnlock()
	return p, ok
}

// ProviderForPath returns the provider registered for filePath's extension, if any.
func (r *Registry) ProviderForPath(filePath string) (LanguageProvider, bool) {
	if r == nil {
		return nil, false
	}
	ext := normalizeExt(filepath.Ext(filePath))
	if ext == "" {
		return nil, false
	}
	r.mu.RLock()
	p, ok := r.byExtension[ext]
	r.mu.RUnlock()
	return p, ok
}

// Resolve selects a LanguageProvider using explicit language first, then hintPath extension,
// falling back to the Go provider when neither is specified.
func (r *Registry) Resolve(language, hintPath string) (LanguageProvider, error) {
	if r == nil {
		return nil, &RefactorError{
			Kind:    KindUnsupportedLanguage,
			Code:    CodeUnsupportedLanguage,
			Message: "refactor provider registry is nil",
		}
	}
	if strutil.IsNonBlank(language) {
		if p, ok := r.Provider(language); ok {
			return p, nil
		}
		return nil, &RefactorError{
			Kind:     KindUnsupportedLanguage,
			Code:     CodeUnsupportedLanguage,
			Message:  "no refactor provider registered for requested language",
			Evidence: normalizeLanguage(language),
			Remediation: []string{
				"Specify a supported language (e.g. go) or register a provider for this language.",
			},
		}
	}
	if strutil.IsNonBlank(hintPath) {
		if p, ok := r.ProviderForPath(hintPath); ok {
			return p, nil
		}
	}
	if p, ok := r.Provider(LanguageGo); ok {
		return p, nil
	}
	return nil, &RefactorError{
		Kind:    KindUnsupportedLanguage,
		Code:    CodeUnsupportedLanguage,
		Message: "no default refactor provider registered",
		Remediation: []string{
			"Register a language provider before invoking refactor or impact operations.",
		},
	}
}

// Languages returns a sorted list of all registered canonical language identifiers.
func (r *Registry) Languages() []string {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	out := sortedProviderKeys(r.byLanguage)
	r.mu.RUnlock()
	return out
}

// Extensions returns a sorted list of all registered file extensions.
func (r *Registry) Extensions() []string {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	out := sortedProviderKeys(r.byExtension)
	r.mu.RUnlock()
	return out
}

func sortedProviderKeys(m map[string]LanguageProvider) []string {
	out := make([]string, 0, len(m))
	for key := range m {
		out = append(out, key)
	}
	sort.Strings(out)
	return out
}

func (r *Registry) executePlan(language, hintPath string, apply bool, planFn func(LanguageProvider) (*Plan, error)) (*Plan, error) {
	provider, err := r.Resolve(language, hintPath)
	if err != nil {
		return nil, err
	}
	plan, err := planFn(provider)
	if err != nil {
		return nil, err
	}
	if apply {
		if err := ApplyPlan(plan); err != nil {
			return plan, err
		}
	}
	return plan, nil
}

// ExecuteRename plans a rename via the resolved provider and applies it only when req.Apply is true.
func (r *Registry) ExecuteRename(ctx context.Context, req RenameRequest) (*Plan, error) {
	return r.executePlan(req.Language, req.DeclFile, req.Apply, func(p LanguageProvider) (*Plan, error) {
		return p.PlanRename(ctx, req)
	})
}

// ExecuteMove plans a symbol move via the resolved provider and applies it only when req.Apply is true.
func (r *Registry) ExecuteMove(ctx context.Context, req MoveRequest) (*Plan, error) {
	return r.executePlan(req.Language, req.FromFile, req.Apply, func(p LanguageProvider) (*Plan, error) {
		return p.PlanMove(ctx, req)
	})
}

// ExecuteEdit plans structured edits via the resolved provider and applies them only when req.Apply is true.
func (r *Registry) ExecuteEdit(ctx context.Context, req EditRequest) (*Plan, error) {
	hint := ""
	if len(req.Edits) > 0 {
		hint = req.Edits[0].File
	}
	return r.executePlan(req.Language, hint, req.Apply, func(p LanguageProvider) (*Plan, error) {
		return p.PlanEdit(ctx, req)
	})
}

// AnalyzeImpact resolves the appropriate provider and computes symbol blast radius.
func (r *Registry) AnalyzeImpact(ctx context.Context, req ImpactRequest) (*ImpactResult, error) {
	provider, err := r.Resolve(req.Language, req.DeclPath)
	if err != nil {
		return nil, err
	}
	return provider.AnalyzeImpact(ctx, req)
}

var (
	defaultRegistryOnce sync.Once
	defaultRegistry     *Registry
)

// DefaultRegistry returns the process-wide default refactor registry with the built-in
// Go provider pre-registered.
func DefaultRegistry() *Registry {
	defaultRegistryOnce.Do(func() {
		defaultRegistry = NewRegistry()
		if err := defaultRegistry.Register(NewGoProvider()); err != nil {
			panic(err)
		}
	})
	return defaultRegistry
}

func normalizeLanguage(lang string) string {
	return strings.ToLower(strings.TrimSpace(lang))
}

func normalizeExt(ext string) string {
	cleaned := strings.ToLower(strings.TrimSpace(ext))
	if cleaned == "" {
		return ""
	}
	if !strings.HasPrefix(cleaned, dotPrefix) {
		cleaned = dotPrefix + cleaned
	}
	return cleaned
}
