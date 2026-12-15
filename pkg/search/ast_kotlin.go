package search

import (
	"bytes"
	"regexp"
	"strings"
)

const (
	// astLangKotlin is the canonical language identifier for the Kotlin AST extractor adapter.
	astLangKotlin = "kotlin"

	kotlinSymKindClass     = "class"
	kotlinSymKindEnum      = "enum"
	kotlinSymKindInterface = "interface"
	kotlinSymKindType      = "type"
	kotlinSymKindFunc      = "func"
	kotlinSymKindMethod    = "method"

	kotlinKeywordEnum   = "enum"
	kotlinKeywordObject = "object"

	tripleQuoteLen = 3
)

var kotlinExtensions = []string{".kt", ".kts"}

var (
	// Kotlin structural declaration matchers (precompiled at package init).
	reKotlinType  = regexp.MustCompile(`^\s*(?:@[A-Za-z_][A-Za-z0-9_.:]*(?:\([^)]*\))?\s+)*(?:(?:public|private|protected|internal|abstract|final|open|sealed|data|inner|value|inline|annotation|companion|expect|actual|external|fun)\s+)*(enum\s+class|class|interface|object)\s+([A-Za-z_][A-Za-z0-9_]*)`)
	reKotlinAlias = regexp.MustCompile(`^\s*(?:@[A-Za-z_][A-Za-z0-9_.:]*(?:\([^)]*\))?\s+)*(?:(?:public|private|protected|internal)\s+)*typealias\s+([A-Za-z_][A-Za-z0-9_]*)`)
	reKotlinFun   = regexp.MustCompile(`^\s*(?:@[A-Za-z_][A-Za-z0-9_.:]*(?:\([^)]*\))?\s+)*(?:(?:public|private|protected|internal|override|open|final|abstract|suspend|inline|infix|operator|tailrec|external|expect|actual)\s+)*fun\s+(?:<[^>]+>\s+)?(?:([A-Za-z_][A-Za-z0-9_.]*(?:<[^>]+>)?\??)\.)?([A-Za-z_][A-Za-z0-9_]*)\s*(?:<[^>]+>)?\s*\(`)
)

// KotlinASTExtractor is a zero-CGO ASTExtractor adapter for Kotlin source and
// script files (.kt, .kts).
type KotlinASTExtractor struct{}

// NewKotlinASTExtractor constructs the built-in Kotlin ASTExtractor adapter.
func NewKotlinASTExtractor() *KotlinASTExtractor {
	return &KotlinASTExtractor{}
}

// Language returns the canonical language identifier ("kotlin").
func (e *KotlinASTExtractor) Language() string {
	return astLangKotlin
}

// Extensions returns the Kotlin file extensions handled by this adapter.
func (e *KotlinASTExtractor) Extensions() []string {
	out := make([]string, len(kotlinExtensions))
	copy(out, kotlinExtensions)
	return out
}

// Extract inspects data for filePath and returns deterministically sorted Kotlin
// structural declarations. Unsafe paths, empty/binary/oversized inputs, and
// malformed or unbalanced syntax fail closed without panicking.
func (e *KotlinASTExtractor) Extract(filePath string, data []byte, opts SearchOptions) ([]Match, error) {
	if isUnsafeASTPath(filePath) || len(data) == 0 || isUnsafeASTInput(data) {
		return nil, nil
	}
	lines := bytes.Split(data, []byte("\n"))
	syms := extractKotlinSymbols(lines)
	return buildPolyglotMatches(filePath, lines, syms, opts)
}

// nestedBlockStringLexer tracks nested /* ... /* ... */ ... */ block comments
// and triple-quoted multiline/raw string literals ("""...""") while masking
// comment and string interiors with spaces to preserve exact byte/column offsets.
type nestedBlockStringLexer struct {
	blockCommentDepth   int
	inTripleQuote       bool
	tripleQuoteEscapes  bool
	singleQuoteLiterals bool
}

func isTripleQuoteAt(raw []byte, i int) bool {
	return i+2 < len(raw) && raw[i] == '"' && raw[i+1] == '"' && raw[i+2] == '"'
}

func (s *nestedBlockStringLexer) scanNestedBlockComment(raw, out []byte, i int) int {
	n := len(raw)
	if raw[i] == '/' && i+1 < n && raw[i+1] == '*' {
		out[i], out[i+1] = ' ', ' '
		s.blockCommentDepth++
		return i + 2
	}
	if raw[i] == '*' && i+1 < n && raw[i+1] == '/' {
		out[i], out[i+1] = ' ', ' '
		s.blockCommentDepth--
		return i + 2
	}
	out[i] = ' '
	return i + 1
}

func (s *nestedBlockStringLexer) scanTripleQuoted(raw, out []byte, i int) int {
	n := len(raw)
	if s.tripleQuoteEscapes && raw[i] == '\\' && i+1 < n {
		out[i], out[i+1] = ' ', ' '
		return i + 2
	}
	if isTripleQuoteAt(raw, i) {
		if !s.tripleQuoteEscapes && i+tripleQuoteLen < n && raw[i+tripleQuoteLen] == '"' {
			out[i] = ' '
			return i + 1
		}
		out[i], out[i+1], out[i+2] = ' ', ' ', ' '
		s.inTripleQuote = false
		return i + tripleQuoteLen
	}
	out[i] = ' '
	return i + 1
}

// sanitizeLine strips single-line comments, nested multi-line block comments,
// triple-quoted multiline/raw strings, and single-line quoted literals while
// preserving exact byte offsets.
func (s *nestedBlockStringLexer) sanitizeLine(raw []byte) string {
	n := len(raw)
	if n == 0 {
		return ""
	}
	out := make([]byte, n)
	for i := 0; i < n; {
		if s.blockCommentDepth > 0 {
			i = s.scanNestedBlockComment(raw, out, i)
			continue
		}
		if s.inTripleQuote {
			i = s.scanTripleQuoted(raw, out, i)
			continue
		}

		ch := raw[i]
		if ch == '/' && i+1 < n {
			next := raw[i+1]
			if next == '/' {
				for j := i; j < n; j++ {
					out[j] = ' '
				}
				break
			}
			if next == '*' {
				out[i], out[i+1] = ' ', ' '
				s.blockCommentDepth++
				i += 2
				continue
			}
		}

		if ch == '"' {
			if isTripleQuoteAt(raw, i) {
				out[i], out[i+1], out[i+2] = ' ', ' ', ' '
				s.inTripleQuote = true
				i += tripleQuoteLen
				continue
			}
			i = consumeCppQuotedLiteral(raw, out, i)
			continue
		}

		if s.singleQuoteLiterals && ch == '\'' {
			i = consumeCppQuotedLiteral(raw, out, i)
			continue
		}

		out[i] = ch
		i++
	}
	return string(out)
}

type declScopeFrame struct {
	name  string
	depth int
}

type declScopeTracker struct {
	stack        []declScopeFrame
	braceDepth   int
	pendingScope string
}

func (t *declScopeTracker) enterDeclScope(name, line string) {
	if strings.Contains(line, "{") {
		if strings.Count(line, "{") > strings.Count(line, "}") {
			t.stack = append(t.stack, declScopeFrame{name: name, depth: t.braceDepth + 1})
		}
		t.pendingScope = ""
		return
	}
	t.pendingScope = name
}

func (t *declScopeTracker) clearPending() {
	t.pendingScope = ""
}

func (t *declScopeTracker) enclosingReceiver() string {
	if len(t.stack) > 0 && t.braceDepth >= t.stack[len(t.stack)-1].depth {
		return t.stack[len(t.stack)-1].name
	}
	return ""
}

func (t *declScopeTracker) advance(line string) {
	if t.pendingScope != "" && strings.Contains(line, "{") {
		if strings.Count(line, "{") > strings.Count(line, "}") {
			t.stack = append(t.stack, declScopeFrame{name: t.pendingScope, depth: t.braceDepth + 1})
		}
		t.pendingScope = ""
	}
	t.braceDepth += strings.Count(line, "{") - strings.Count(line, "}")
	if t.braceDepth < 0 {
		t.braceDepth = 0
	}
	for len(t.stack) > 0 && t.braceDepth < t.stack[len(t.stack)-1].depth {
		t.stack = t.stack[:len(t.stack)-1]
	}
}

func normalizeKotlinTypeKind(rawKind string) string {
	trimmed := strings.TrimSpace(rawKind)
	if strings.HasPrefix(trimmed, kotlinKeywordEnum) {
		return kotlinSymKindEnum
	}
	if trimmed == kotlinKeywordObject {
		return kotlinSymKindClass
	}
	return trimmed
}

func normalizeKotlinExtReceiver(rawRecv string) string {
	base := strings.Split(rawRecv, "<")[0]
	return strings.TrimRight(base, "?")
}

func matchKotlinDecl(line string, lineNo int, scopes *declScopeTracker) (polyglotSymbol, bool) {
	if m := reKotlinType.FindStringSubmatchIndex(line); m != nil {
		kind := normalizeKotlinTypeKind(line[m[2]:m[3]])
		name := line[m[4]:m[5]]
		scopes.enterDeclScope(name, line)
		return polyglotSymbol{
			Kind:   kind,
			Name:   name,
			Line:   lineNo,
			Column: m[4] + 1,
		}, true
	}
	if m := reKotlinAlias.FindStringSubmatchIndex(line); m != nil {
		scopes.clearPending()
		return polyglotSymbol{
			Kind:   kotlinSymKindType,
			Name:   line[m[2]:m[3]],
			Line:   lineNo,
			Column: m[2] + 1,
		}, true
	}
	if m := reKotlinFun.FindStringSubmatchIndex(line); m != nil {
		scopes.clearPending()
		recv := ""
		if m[2] >= 0 && m[3] >= 0 {
			recv = normalizeKotlinExtReceiver(line[m[2]:m[3]])
		}
		kind := kotlinSymKindFunc
		if recv != "" {
			kind = kotlinSymKindMethod
		} else if enclosing := scopes.enclosingReceiver(); enclosing != "" {
			kind = kotlinSymKindMethod
			recv = enclosing
		}
		return polyglotSymbol{
			Kind:     kind,
			Name:     line[m[4]:m[5]],
			Receiver: recv,
			Line:     lineNo,
			Column:   m[4] + 1,
		}, true
	}
	return polyglotSymbol{}, false
}

func extractKotlinSymbols(lines [][]byte) []polyglotSymbol {
	var syms []polyglotSymbol
	lexer := nestedBlockStringLexer{
		tripleQuoteEscapes:  false,
		singleQuoteLiterals: true,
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

		if sym, ok := matchKotlinDecl(line, i+1, &scopes); ok {
			syms = append(syms, sym)
		}
		scopes.advance(line)
	}
	return syms
}
