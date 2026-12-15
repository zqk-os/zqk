package search

import (
	"bytes"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"

	"github.com/zqk-os/zqk/pkg/errfmt"
)

const (
	// DefaultMaxASTFileBytes caps the maximum source file size (4 MiB) inspected by
	// in-process AST extractors so oversized or generated bundles fail closed safely.
	DefaultMaxASTFileBytes = 4 * 1024 * 1024

	// DefaultMaxASTLineBytes caps the maximum single-line length (64 KiB) scanned
	// by line-oriented AST extractors so minified or adversarial lines cannot stall matching.
	DefaultMaxASTLineBytes = 64 * 1024

	// astLangGo is the canonical language identifier for the Go AST extractor adapter.
	astLangGo = "go"
	// astLangTypeScript is the canonical language identifier for the TS/JS AST extractor adapter.
	astLangTypeScript = "typescript"
	// astLangPython is the canonical language identifier for the Python AST extractor adapter.
	astLangPython = "python"
	// astLangRust is the canonical language identifier for the Rust AST extractor adapter.
	astLangRust = "rust"
)

// ASTExtractor defines the language-agnostic adapter contract for extracting
// structural symbol declarations from a source file.
type ASTExtractor interface {
	// Language returns the canonical language identifier for this extractor.
	Language() string
	// Extensions returns the file extensions handled by this extractor (e.g. ".go", ".ts").
	Extensions() []string
	// Extract inspects data for filePath and returns matching structural declarations.
	Extract(filePath string, data []byte, opts SearchOptions) ([]Match, error)
}

// ASTExtractorRegistry is a thread-safe, extension-keyed registry of ASTExtractor adapters.
type ASTExtractorRegistry struct {
	mu         sync.RWMutex
	extractors map[string]ASTExtractor
}

// NewASTExtractorRegistry constructs an empty ASTExtractorRegistry.
func NewASTExtractorRegistry() *ASTExtractorRegistry {
	return &ASTExtractorRegistry{
		extractors: make(map[string]ASTExtractor),
	}
}

// normalizeASTExt canonicalizes a file extension to lowercase with a leading dot.
func normalizeASTExt(ext string) string {
	cleaned := strings.ToLower(strings.TrimSpace(ext))
	if cleaned == "" {
		return ""
	}
	if !strings.HasPrefix(cleaned, ".") {
		cleaned = "." + cleaned
	}
	return cleaned
}

// Register binds extractor to each normalized file extension it declares.
// Nil extractors and empty extensions are ignored safely.
func (r *ASTExtractorRegistry) Register(extractor ASTExtractor) {
	if r == nil || extractor == nil {
		return
	}
	exts := extractor.Extensions()
	if len(exts) == 0 {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, raw := range exts {
		if norm := normalizeASTExt(raw); norm != "" {
			r.extractors[norm] = extractor
		}
	}
}

// ForPath returns the registered ASTExtractor for filePath's extension, if any.
func (r *ASTExtractorRegistry) ForPath(filePath string) (ASTExtractor, bool) {
	if r == nil {
		return nil, false
	}
	ext := normalizeASTExt(filepath.Ext(filePath))
	if ext == "" {
		return nil, false
	}
	r.mu.RLock()
	extractor, ok := r.extractors[ext]
	r.mu.RUnlock()
	return extractor, ok
}

// SupportedExtensions returns a deterministic, sorted list of all registered file extensions.
func (r *ASTExtractorRegistry) SupportedExtensions() []string {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	exts := make([]string, 0, len(r.extractors))
	for ext := range r.extractors {
		exts = append(exts, ext)
	}
	r.mu.RUnlock()
	sort.Strings(exts)
	return exts
}

var (
	defaultASTRegistryOnce sync.Once
	defaultASTRegistry     *ASTExtractorRegistry
)

// DefaultASTRegistry returns the process-wide default ASTExtractorRegistry
// populated with the built-in Go, TypeScript/JavaScript, C/C++, Ruby, and polyglot adapters.
func DefaultASTRegistry() *ASTExtractorRegistry {
	defaultASTRegistryOnce.Do(func() {
		reg := NewASTExtractorRegistry()
		reg.Register(NewGoASTExtractor())
		reg.Register(NewTypeScriptJSExtractor())
		reg.Register(NewCCppASTExtractor())
		reg.Register(NewRubyASTExtractor())
		registerBuiltinPolyglotExtractors(reg)
		defaultASTRegistry = reg
	})
	return defaultASTRegistry
}

// isUnsafeASTInput fails closed on binary files (containing NUL bytes) or
// oversized files exceeding DefaultMaxASTFileBytes.
func isUnsafeASTInput(data []byte) bool {
	if len(data) > DefaultMaxASTFileBytes {
		return true
	}
	return bytes.IndexByte(data, 0) != -1
}

// isUnsafeASTPath rejects empty paths, NUL-containing paths, or paths with parent-directory
// traversal segments ("..") so extractors fail closed on untrusted path inputs.
func isUnsafeASTPath(filePath string) bool {
	if strings.TrimSpace(filePath) == "" || strings.IndexByte(filePath, 0) != -1 {
		return true
	}
	normalized := strings.ReplaceAll(filePath, "\\", "/")
	for _, seg := range strings.Split(normalized, "/") {
		if seg == ".." {
			return true
		}
	}
	return false
}

// compileASTQueryRegex compiles opts.Query when opts.Regex is enabled.
func compileASTQueryRegex(opts SearchOptions) (*regexp.Regexp, error) {
	if !opts.Regex || opts.Query == "" {
		return nil, nil
	}
	re, err := regexp.Compile(opts.Query)
	if err != nil {
		return nil, errfmt.Errorf("invalid AST search regular expression: %w", err)
	}
	return re, nil
}

// buildPolyglotMatches filters extracted symbols according to opts and returns
// deterministically sorted Match records.
func buildPolyglotMatches(filePath string, lines [][]byte, syms []polyglotSymbol, opts SearchOptions) ([]Match, error) {
	queryRegex, err := compileASTQueryRegex(opts)
	if err != nil {
		return nil, err
	}

	numLines := len(lines)
	var matches []Match
	for _, sym := range syms {
		if !matchASTKind(opts.ASTKind, sym.Kind) {
			continue
		}
		if opts.ASTReceiver != "" && (sym.Receiver == "" || !matchASTReceiver(opts.ASTReceiver, sym.Receiver, opts.CaseInsensitive)) {
			continue
		}
		if !matchASTName(opts.Query, sym.Name, queryRegex, opts.CaseInsensitive) {
			continue
		}

		lineIdx := sym.Line - 1
		lineContent := ""
		if lineIdx >= 0 && lineIdx < numLines {
			lineContent = string(lines[lineIdx])
		}
		before, after := collectASTContext(lines, lineIdx, opts.ContextLines)

		matches = append(matches, Match{
			File:          filePath,
			Line:          sym.Line,
			Column:        sym.Column,
			EndLine:       sym.Line,
			LineContent:   lineContent,
			ContextBefore: before,
			ContextAfter:  after,
			SymbolKind:    sym.Kind,
			SymbolName:    sym.Name,
			Receiver:      sym.Receiver,
		})
	}
	sortMatchesDeterministically(matches)
	return matches, nil
}

// polyglotFuncExtractor adapts a line-oriented symbol extraction function into
// the common ASTExtractor interface.
type polyglotFuncExtractor struct {
	language string
	exts     []string
	extract  func(lines [][]byte) []polyglotSymbol
}

func (p *polyglotFuncExtractor) Language() string {
	return p.language
}

func (p *polyglotFuncExtractor) Extensions() []string {
	out := make([]string, len(p.exts))
	copy(out, p.exts)
	return out
}

func (p *polyglotFuncExtractor) Extract(filePath string, data []byte, opts SearchOptions) ([]Match, error) {
	if isUnsafeASTInput(data) {
		return nil, nil
	}
	lines := bytes.Split(data, []byte("\n"))
	syms := p.extract(lines)
	return buildPolyglotMatches(filePath, lines, syms, opts)
}

func registerBuiltinPolyglotExtractors(reg *ASTExtractorRegistry) {
	builtins := []*polyglotFuncExtractor{
		{
			language: "csharp",
			exts:     []string{".cs"},
			extract:  extractCSharpSymbols,
		},
		{
			language: "java",
			exts:     []string{".java"},
			extract:  extractJavaSymbols,
		},
		{
			language: "kotlin",
			exts:     []string{".kt", ".kts"},
			extract:  extractKotlinSymbols,
		},
		{
			language: "swift",
			exts:     []string{".swift"},
			extract:  extractSwiftSymbols,
		},
		{
			language: "vue",
			exts:     []string{".vue"},
			extract:  extractVueSymbols,
		},
		{
			language: "php",
			exts:     []string{".php"},
			extract:  extractPHPSymbols,
		},
		{
			language: "shell",
			exts:     []string{".sh", ".bash", ".zsh"},
			extract:  extractShellSymbols,
		},
	}
	for _, ext := range builtins {
		reg.Register(ext)
	}
}

var searchLanguageExtensions = map[string][]string{
	"go":         {".go"},
	"golang":     {".go"},
	"c":          {".c", ".h"},
	"cpp":        {".cpp", ".cc", ".cxx", ".hpp", ".hh", ".hxx"},
	"c++":        {".cpp", ".cc", ".cxx", ".hpp", ".hh", ".hxx"},
	"c_cpp":      {".c", ".h", ".cpp", ".cc", ".cxx", ".hpp", ".hh", ".hxx"},
	"rust":       {".rs"},
	"rs":         {".rs"},
	"java":       {".java"},
	"csharp":     {".cs"},
	"cs":         {".cs"},
	"c#":         {".cs"},
	"python":     {".py"},
	"py":         {".py"},
	"typescript": {".ts"},
	"ts":         {".ts"},
	"react":      {".tsx", ".jsx"},
	"tsx":        {".tsx"},
	"jsx":        {".jsx"},
	"javascript": {".js", ".mjs", ".cjs"},
	"js":         {".js", ".mjs", ".cjs"},
	"vue":        {".vue"},
	"shell":      {".sh", ".bash", ".zsh"},
	"sh":         {".sh", ".bash", ".zsh"},
	"bash":       {".sh", ".bash", ".zsh"},
	"zsh":        {".sh", ".bash", ".zsh"},
	"ruby":       {".rb"},
	"rb":         {".rb"},
	"kotlin":     {".kt", ".kts"},
	"kt":         {".kt", ".kts"},
	"kts":        {".kt", ".kts"},
	"swift":      {".swift"},
	"php":        {".php"},
}

// ExtensionsForLanguages resolves one or more language names (each optionally
// comma-separated, e.g. "ts,js", "cpp", "ruby", "csharp") into a deduplicated
// slice of canonical file extensions. Unknown languages fail closed with an error.
func ExtensionsForLanguages(rawLangs []string) ([]string, error) {
	var langs []string
	seenLang := make(map[string]struct{})
	for _, entry := range rawLangs {
		for _, part := range strings.Split(entry, ",") {
			lang := strings.ToLower(strings.TrimSpace(part))
			if lang == "" {
				continue
			}
			if _, exists := seenLang[lang]; !exists {
				seenLang[lang] = struct{}{}
				langs = append(langs, lang)
			}
		}
	}
	if len(langs) == 0 {
		return nil, nil
	}
	seenExt := make(map[string]struct{})
	var exts []string
	for _, lang := range langs {
		mapped, ok := searchLanguageExtensions[lang]
		if !ok {
			return nil, errfmt.Errorf("unsupported language %q for --lang (supported: go, c, cpp, rust, java, csharp, kotlin, swift, python, typescript, react, javascript, vue, shell, ruby, php)", lang)
		}
		for _, ext := range mapped {
			if _, exists := seenExt[ext]; !exists {
				seenExt[ext] = struct{}{}
				exts = append(exts, ext)
			}
		}
	}
	return exts, nil
}
