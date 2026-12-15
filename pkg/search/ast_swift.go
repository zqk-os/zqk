package search

import (
	"bytes"
	"regexp"
	"strings"
)

const (
	// astLangSwift is the canonical language identifier for the Swift AST extractor adapter.
	astLangSwift = "swift"

	swiftSymKindClass     = "class"
	swiftSymKindStruct    = "struct"
	swiftSymKindEnum      = "enum"
	swiftSymKindInterface = "interface"
	swiftSymKindType      = "type"
	swiftSymKindFunc      = "func"
	swiftSymKindMethod    = "method"

	swiftKeywordProtocol  = "protocol"
	swiftKeywordActor     = "actor"
	swiftKeywordExtension = "extension"
)

var swiftExtensions = []string{".swift"}

var (
	// Swift structural declaration matchers (precompiled at package init).
	reSwiftType  = regexp.MustCompile(`^\s*(?:@[A-Za-z_][A-Za-z0-9_]*(?:\([^)]*\))?\s+)*(?:(?:public|private|fileprivate|internal|open|package|final|indirect|nonisolated|distributed)\s+)*(class|struct|enum|protocol|actor|extension)\s+([A-Za-z_][A-Za-z0-9_]*)`)
	reSwiftAlias = regexp.MustCompile(`^\s*(?:@[A-Za-z_][A-Za-z0-9_]*(?:\([^)]*\))?\s+)*(?:(?:public|private|fileprivate|internal|open|package)\s+)*typealias\s+([A-Za-z_][A-Za-z0-9_]*)`)
	reSwiftFunc  = regexp.MustCompile(`^\s*(?:@[A-Za-z_][A-Za-z0-9_]*(?:\([^)]*\))?\s+)*(?:(?:public|private|fileprivate|internal|open|package|static|class|override|mutating|nonmutating|final|nonisolated|async|convenience|required)\s+)*func\s+([A-Za-z_][A-Za-z0-9_]*)\s*(?:<[^>]+>)?\s*\(`)
)

// SwiftASTExtractor is a zero-CGO ASTExtractor adapter for Swift source files (.swift).
type SwiftASTExtractor struct{}

// NewSwiftASTExtractor constructs the built-in Swift ASTExtractor adapter.
func NewSwiftASTExtractor() *SwiftASTExtractor {
	return &SwiftASTExtractor{}
}

// Language returns the canonical language identifier ("swift").
func (e *SwiftASTExtractor) Language() string {
	return astLangSwift
}

// Extensions returns the Swift file extensions handled by this adapter.
func (e *SwiftASTExtractor) Extensions() []string {
	out := make([]string, len(swiftExtensions))
	copy(out, swiftExtensions)
	return out
}

// Extract inspects data for filePath and returns deterministically sorted Swift
// structural declarations. Unsafe paths, empty/binary/oversized inputs, and
// malformed or unbalanced syntax fail closed without panicking.
func (e *SwiftASTExtractor) Extract(filePath string, data []byte, opts SearchOptions) ([]Match, error) {
	if isUnsafeASTPath(filePath) || len(data) == 0 || isUnsafeASTInput(data) {
		return nil, nil
	}
	lines := bytes.Split(data, []byte("\n"))
	syms := extractSwiftSymbols(lines)
	return buildPolyglotMatches(filePath, lines, syms, opts)
}

func normalizeSwiftTypeKind(rawKind string) string {
	switch rawKind {
	case swiftKeywordProtocol:
		return swiftSymKindInterface
	case swiftKeywordActor:
		return swiftSymKindClass
	default:
		return rawKind
	}
}

func matchSwiftDecl(line string, lineNo int, scopes *declScopeTracker) (polyglotSymbol, bool) {
	if m := reSwiftType.FindStringSubmatchIndex(line); m != nil {
		rawKind := line[m[2]:m[3]]
		name := line[m[4]:m[5]]
		scopes.enterDeclScope(name, line)
		if rawKind == swiftKeywordExtension {
			return polyglotSymbol{}, false
		}
		return polyglotSymbol{
			Kind:   normalizeSwiftTypeKind(rawKind),
			Name:   name,
			Line:   lineNo,
			Column: m[4] + 1,
		}, true
	}
	if m := reSwiftAlias.FindStringSubmatchIndex(line); m != nil {
		scopes.clearPending()
		return polyglotSymbol{
			Kind:   swiftSymKindType,
			Name:   line[m[2]:m[3]],
			Line:   lineNo,
			Column: m[2] + 1,
		}, true
	}
	if m := reSwiftFunc.FindStringSubmatchIndex(line); m != nil {
		scopes.clearPending()
		kind := swiftSymKindFunc
		recv := scopes.enclosingReceiver()
		if recv != "" {
			kind = swiftSymKindMethod
		}
		return polyglotSymbol{
			Kind:     kind,
			Name:     line[m[2]:m[3]],
			Receiver: recv,
			Line:     lineNo,
			Column:   m[2] + 1,
		}, true
	}
	return polyglotSymbol{}, false
}

func extractSwiftSymbols(lines [][]byte) []polyglotSymbol {
	var syms []polyglotSymbol
	lexer := nestedBlockStringLexer{
		tripleQuoteEscapes:  true,
		singleQuoteLiterals: false,
	}
	var scopes declScopeTracker

	for i, raw := range lines {
		if len(raw) > DefaultMaxASTLineBytes {
			continue
		}
		line := lexer.sanitizeLine(raw)
		if strings.TrimSpace(line) == "" {
			continue
		}

		if sym, ok := matchSwiftDecl(line, i+1, &scopes); ok {
			syms = append(syms, sym)
		}
		scopes.advance(line)
	}
	return syms
}
