package search

import (
	"bytes"
	"regexp"
	"strings"
)

const (
	// astLangCCpp is the canonical language identifier for the C/C++ AST extractor adapter.
	astLangCCpp = "c_cpp"

	cppSymKindClass     = "class"
	cppSymKindStruct    = "struct"
	cppSymKindUnion     = "union"
	cppSymKindEnum      = "enum"
	cppSymKindNamespace = "namespace"
	cppSymKindTypedef   = "typedef"
	cppSymKindFunc      = "func"
	cppSymKindMethod    = "method"

	// cppMaxRawStringDelimLen is the C++ standard maximum delimiter length for raw string literals.
	cppMaxRawStringDelimLen = 16
)

var cppExtensions = []string{".c", ".h", ".cpp", ".cc", ".cxx", ".hpp", ".hh", ".hxx"}

var (
	// C / C++ structural declaration matchers (precompiled at package init).
	reCppNamespace     = regexp.MustCompile(`^\s*(?:inline\s+)?namespace\s+([A-Za-z_][A-Za-z0-9_:]*)`)
	reCppClassStruct   = regexp.MustCompile(`^\s*(?:template\s*<[^>]*>\s*)?(?:typedef\s+)?(class|struct|union)\s+(?:alignas\([^)]*\)\s+)?(?:[A-Z0-9_]+_API\s+)?([A-Za-z_][A-Za-z0-9_]*)\b`)
	reCppEnum          = regexp.MustCompile(`^\s*(?:typedef\s+)?enum\s+(?:class\s+|struct\s+)?([A-Za-z_][A-Za-z0-9_]*)\b`)
	reCppTypedefAlias  = regexp.MustCompile(`^\s*\}\s*([A-Za-z_][A-Za-z0-9_]*)\s*;`)
	reCppTypedefFnPtr  = regexp.MustCompile(`^\s*typedef\s+[^;]*\(\s*\*\s*([A-Za-z_][A-Za-z0-9_]*)\s*\)\s*\([^;]*\)\s*;`)
	reCppTypedefSimple = regexp.MustCompile(`^\s*typedef\s+[^;]*\b([A-Za-z_][A-Za-z0-9_]*)\s*(?:\[[^\]]*\])?\s*;`)
	reCppOutOfLine     = regexp.MustCompile(`^\s*(?:template\s*<[^>]*>\s*)?(?:[\w:*&<>~\[\]\s]+?\s+)?([A-Za-z_][A-Za-z0-9_]*)(?:<[^>]*>)?::(~?[A-Za-z_][A-Za-z0-9_]*)\s*\(`)
	reCppFunc          = regexp.MustCompile(`^\s*(?:template\s*<[^>]*>\s*)?(?:(?:static|inline|extern(?:\s+"[^"]*")?|virtual|constexpr|consteval|explicit|friend|unsigned|signed|const|volatile|struct|enum)\s+)*(?:[A-Za-z_][A-Za-z0-9_:<>]*[\s*&]+)+([A-Za-z_][A-Za-z0-9_]*)\s*\(`)
	reCppMethodInCls   = regexp.MustCompile(`^\s*(?:template\s*<[^>]*>\s*)?(?:(?:virtual|static|inline|constexpr|consteval|explicit|friend|override|final|const|unsigned|signed)\s+)*(?:[A-Za-z_][A-Za-z0-9_:<>]*[\s*&]+)?(~?[A-Za-z_][A-Za-z0-9_]*)\s*\(`)
)

var cCppControlKeywords = map[string]bool{
	"if": true, "for": true, "while": true, "switch": true, "catch": true,
	"return": true, "sizeof": true, "alignof": true, "decltype": true,
	"else": true, "do": true, "delete": true, "new": true, "throw": true,
	"static_assert": true, "namespace": true, "using": true, "typedef": true,
}

// CCppASTExtractor is a zero-dependency ASTExtractor adapter for C and C++
// (.c, .h, .cpp, .cc, .cxx, .hpp, .hh, .hxx).
type CCppASTExtractor struct{}

// NewCCppASTExtractor constructs the built-in C/C++ ASTExtractor adapter.
func NewCCppASTExtractor() *CCppASTExtractor {
	return &CCppASTExtractor{}
}

// Language returns the canonical language identifier ("c_cpp").
func (e *CCppASTExtractor) Language() string {
	return astLangCCpp
}

// Extensions returns the C and C++ file extensions handled by this adapter.
func (e *CCppASTExtractor) Extensions() []string {
	out := make([]string, len(cppExtensions))
	copy(out, cppExtensions)
	return out
}

// Extract parses data for filePath and returns deterministically sorted matches.
// Binary files (containing NUL bytes), oversized files, and malformed syntax
// fail closed without panicking.
func (e *CCppASTExtractor) Extract(filePath string, data []byte, opts SearchOptions) ([]Match, error) {
	if isUnsafeASTInput(data) {
		return nil, nil
	}
	lines := bytes.Split(data, []byte("\n"))
	syms := extractCCppSymbols(lines)
	return buildPolyglotMatches(filePath, lines, syms, opts)
}

// cppLexerState tracks multi-line block comments, C++ raw string literals, and
// preprocessor line continuations while masking interiors with spaces to preserve
// exact byte/column offsets.
type cppLexerState struct {
	inBlockComment bool
	inRawString    bool
	rawStringEnd   []byte
	inPreprocessor bool
}

func isCppIdentByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_'
}

// matchCppRawStringStart checks whether raw[pos:] begins a C++ raw string literal
// R"delim( and returns the index immediately after '(' and the closing delimiter ")delim\"".
func matchCppRawStringStart(raw []byte, pos int) (afterParen int, endMarker []byte, ok bool) {
	n := len(raw)
	if pos+2 >= n || raw[pos] != 'R' || raw[pos+1] != '"' {
		return 0, nil, false
	}
	// Ensure 'R' is not the tail of a regular identifier (allowing encoding prefixes u8/u/U/L).
	if pos > 0 && isCppIdentByte(raw[pos-1]) {
		validPrefix := false
		switch raw[pos-1] {
		case 'u', 'U', 'L':
			validPrefix = pos == 1 || !isCppIdentByte(raw[pos-2])
		case '8':
			validPrefix = pos >= 2 && raw[pos-2] == 'u' && (pos == 2 || !isCppIdentByte(raw[pos-3]))
		}
		if !validPrefix {
			return 0, nil, false
		}
	}

	delimStart := pos + 2
	maxEnd := delimStart + cppMaxRawStringDelimLen + 1
	if maxEnd > n {
		maxEnd = n
	}
	for j := delimStart; j < maxEnd; j++ {
		c := raw[j]
		if c == '(' {
			delim := raw[delimStart:j]
			var marker bytes.Buffer
			marker.WriteByte(')')
			marker.Write(delim)
			marker.WriteByte('"')
			return j + 1, marker.Bytes(), true
		}
		if c == ' ' || c == '\t' || c == '\r' || c == ')' || c == '\\' || c == '"' {
			return 0, nil, false
		}
	}
	return 0, nil, false
}

func endsWithLineContinuation(raw []byte) bool {
	trimmed := bytes.TrimRight(raw, " \t\r")
	return len(trimmed) > 0 && trimmed[len(trimmed)-1] == '\\'
}

func (s *cppLexerState) scanBlockComment(raw, out []byte, i int) int {
	if raw[i] == '*' && i+1 < len(raw) && raw[i+1] == '/' {
		out[i] = ' '
		out[i+1] = ' '
		s.inBlockComment = false
		return i + 2
	}
	out[i] = ' '
	return i + 1
}

func (s *cppLexerState) scanRawString(raw, out []byte, i int) int {
	if len(s.rawStringEnd) > 0 && bytes.HasPrefix(raw[i:], s.rawStringEnd) {
		endLen := len(s.rawStringEnd)
		for j := 0; j < endLen-1; j++ {
			out[i+j] = ' '
		}
		out[i+endLen-1] = '"'
		s.inRawString = false
		s.rawStringEnd = nil
		return i + endLen
	}
	out[i] = ' '
	return i + 1
}

func consumeCppQuotedLiteral(raw, out []byte, i int) int {
	n := len(raw)
	quote := raw[i]
	out[i] = quote
	i++
	for i < n {
		if raw[i] == '\\' && i+1 < n {
			out[i] = ' '
			out[i+1] = ' '
			i += 2
			continue
		}
		if raw[i] == quote {
			out[i] = quote
			return i + 1
		}
		out[i] = ' '
		i++
	}
	return i
}

// sanitizeLine strips single-line comments, multi-line block comments, string
// literals, raw string literals, char literals, and preprocessor directives
// while preserving exact byte offsets.
func (s *cppLexerState) sanitizeLine(raw []byte) string {
	n := len(raw)
	if n == 0 {
		s.inPreprocessor = false
		return ""
	}
	if s.inPreprocessor {
		s.inPreprocessor = endsWithLineContinuation(raw)
		return ""
	}
	if !s.inBlockComment && !s.inRawString {
		trimmedLeft := bytes.TrimLeft(raw, " \t")
		if len(trimmedLeft) > 0 && trimmedLeft[0] == '#' {
			s.inPreprocessor = endsWithLineContinuation(raw)
			return ""
		}
	}

	out := make([]byte, n)
	for i := 0; i < n; {
		if s.inBlockComment {
			i = s.scanBlockComment(raw, out, i)
			continue
		}
		if s.inRawString {
			i = s.scanRawString(raw, out, i)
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
				out[i] = ' '
				out[i+1] = ' '
				s.inBlockComment = true
				i += 2
				continue
			}
		}

		if ch == 'R' {
			if afterParen, endMarker, ok := matchCppRawStringStart(raw, i); ok {
				out[i] = ' '
				out[i+1] = '"'
				for j := i + 2; j < afterParen; j++ {
					out[j] = ' '
				}
				s.inRawString = true
				s.rawStringEnd = endMarker
				i = afterParen
				continue
			}
		}

		if ch == '"' || ch == '\'' {
			i = consumeCppQuotedLiteral(raw, out, i)
			continue
		}

		out[i] = ch
		i++
	}
	return string(out)
}

type cppScopeFrame struct {
	name  string
	depth int
}

type cppTypedefPrefixRule struct {
	prefix string
	kind   string
}

var cppTypedefPrefixRules = []cppTypedefPrefixRule{
	{prefix: "typedef struct", kind: cppSymKindStruct},
	{prefix: "typedef union", kind: cppSymKindUnion},
	{prefix: "typedef enum", kind: cppSymKindEnum},
}

func matchCppAggregateTypedefPrefix(trimmed string) (string, bool) {
	for _, rule := range cppTypedefPrefixRules {
		if strings.HasPrefix(trimmed, rule.prefix) {
			return rule.kind, true
		}
	}
	return "", false
}

type cppSymbolParser struct {
	syms               []polyglotSymbol
	lexer              cppLexerState
	classStack         []cppScopeFrame
	nsDepths           []int
	braceDepth         int
	pendingClass       string
	pendingNamespace   bool
	pendingTypedefKind string
}

func (p *cppSymbolParser) matchNonAggregateTypedef(line string, lineNo int) bool {
	for _, re := range []*regexp.Regexp{reCppTypedefFnPtr, reCppTypedefSimple} {
		if m := re.FindStringSubmatchIndex(line); m != nil {
			p.syms = append(p.syms, polyglotSymbol{
				Kind:   cppSymKindTypedef,
				Name:   line[m[2]:m[3]],
				Line:   lineNo,
				Column: m[2] + 1,
			})
			return true
		}
	}
	return false
}

func (p *cppSymbolParser) matchPrimaryDecl(line, trimmed string, lineNo int) bool {
	if m := reCppNamespace.FindStringSubmatchIndex(line); m != nil && !strings.Contains(line, "=") {
		p.syms = append(p.syms, polyglotSymbol{
			Kind:   cppSymKindNamespace,
			Name:   line[m[2]:m[3]],
			Line:   lineNo,
			Column: m[2] + 1,
		})
		if strings.Contains(line, "{") {
			if strings.Count(line, "{") > strings.Count(line, "}") {
				p.nsDepths = append(p.nsDepths, p.braceDepth+1)
			}
			p.pendingNamespace = false
		} else if !strings.HasSuffix(trimmed, ";") {
			p.pendingNamespace = true
		}
		return true
	}

	if strings.HasPrefix(trimmed, "namespace") && strings.Contains(trimmed, "{") && !strings.Contains(trimmed, "}") {
		p.nsDepths = append(p.nsDepths, p.braceDepth+1)
		return true
	}

	if m := reCppEnum.FindStringSubmatchIndex(line); m != nil && (!strings.HasSuffix(trimmed, ";") || strings.Contains(line, "{")) {
		p.syms = append(p.syms, polyglotSymbol{
			Kind:   cppSymKindEnum,
			Name:   line[m[2]:m[3]],
			Line:   lineNo,
			Column: m[2] + 1,
		})
		return true
	}

	if m := reCppClassStruct.FindStringSubmatchIndex(line); m != nil && (!strings.HasSuffix(trimmed, ";") || strings.Contains(line, "{")) {
		kind := line[m[2]:m[3]]
		name := line[m[4]:m[5]]
		p.syms = append(p.syms, polyglotSymbol{
			Kind:   kind,
			Name:   name,
			Line:   lineNo,
			Column: m[4] + 1,
		})
		if strings.Contains(line, "{") {
			if strings.Count(line, "{") > strings.Count(line, "}") {
				p.classStack = append(p.classStack, cppScopeFrame{name: name, depth: p.braceDepth + 1})
			}
			p.pendingClass = ""
		} else {
			p.pendingClass = name
		}
		return true
	}

	if strings.HasPrefix(trimmed, "typedef ") {
		if _, isAggregate := matchCppAggregateTypedefPrefix(trimmed); !isAggregate {
			return p.matchNonAggregateTypedef(line, lineNo)
		}
	}

	if m := reCppOutOfLine.FindStringSubmatchIndex(line); m != nil && !strings.HasSuffix(trimmed, ";") {
		recv := line[m[2]:m[3]]
		name := line[m[4]:m[5]]
		if !cCppControlKeywords[name] && recv != "std" {
			p.syms = append(p.syms, polyglotSymbol{
				Kind:     cppSymKindMethod,
				Name:     name,
				Receiver: recv,
				Line:     lineNo,
				Column:   m[4] + 1,
			})
			return true
		}
	}

	return false
}

func (p *cppSymbolParser) matchMemberOrFunc(line, trimmed string, lineNo int) {
	if len(p.classStack) > 0 {
		if p.braceDepth == p.classStack[len(p.classStack)-1].depth &&
			!strings.HasSuffix(trimmed, ":") &&
			!strings.HasPrefix(trimmed, "using ") &&
			!strings.HasPrefix(trimmed, "typedef ") {
			if m := reCppMethodInCls.FindStringSubmatchIndex(line); m != nil {
				name := line[m[2]:m[3]]
				if !cCppControlKeywords[name] {
					p.syms = append(p.syms, polyglotSymbol{
						Kind:     cppSymKindMethod,
						Name:     name,
						Receiver: p.classStack[len(p.classStack)-1].name,
						Line:     lineNo,
						Column:   m[2] + 1,
					})
				}
			}
		}
		return
	}

	topLevelDepth := 0
	if len(p.nsDepths) > 0 {
		topLevelDepth = p.nsDepths[len(p.nsDepths)-1]
	}
	if p.braceDepth == topLevelDepth && (strings.Contains(line, "{") || !strings.HasSuffix(trimmed, ";")) {
		if m := reCppFunc.FindStringSubmatchIndex(line); m != nil {
			name := line[m[2]:m[3]]
			if !cCppControlKeywords[name] {
				p.syms = append(p.syms, polyglotSymbol{
					Kind:   cppSymKindFunc,
					Name:   name,
					Line:   lineNo,
					Column: m[2] + 1,
				})
			}
		}
	}
}

func (p *cppSymbolParser) advanceBraces(line string) {
	if p.pendingClass != "" && strings.Contains(line, "{") {
		if strings.Count(line, "{") > strings.Count(line, "}") {
			p.classStack = append(p.classStack, cppScopeFrame{name: p.pendingClass, depth: p.braceDepth + 1})
		}
		p.pendingClass = ""
	}
	if p.pendingNamespace && strings.Contains(line, "{") {
		if strings.Count(line, "{") > strings.Count(line, "}") {
			p.nsDepths = append(p.nsDepths, p.braceDepth+1)
		}
		p.pendingNamespace = false
	}

	p.braceDepth += strings.Count(line, "{") - strings.Count(line, "}")
	if p.braceDepth < 0 {
		p.braceDepth = 0
	}
	for len(p.classStack) > 0 && p.braceDepth < p.classStack[len(p.classStack)-1].depth {
		p.classStack = p.classStack[:len(p.classStack)-1]
	}
	for len(p.nsDepths) > 0 && p.braceDepth < p.nsDepths[len(p.nsDepths)-1] {
		p.nsDepths = p.nsDepths[:len(p.nsDepths)-1]
	}
}

func extractCCppSymbols(lines [][]byte) []polyglotSymbol {
	var p cppSymbolParser
	for i, raw := range lines {
		line := p.lexer.sanitizeLine(raw)
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}

		lineNo := i + 1
		if kind, ok := matchCppAggregateTypedefPrefix(trimmed); ok && !strings.HasSuffix(trimmed, ";") {
			p.pendingTypedefKind = kind
		}
		if p.pendingTypedefKind != "" {
			if m := reCppTypedefAlias.FindStringSubmatchIndex(line); m != nil {
				p.syms = append(p.syms, polyglotSymbol{
					Kind:   p.pendingTypedefKind,
					Name:   line[m[2]:m[3]],
					Line:   lineNo,
					Column: m[2] + 1,
				})
				p.pendingTypedefKind = ""
			}
		}

		if !p.matchPrimaryDecl(line, trimmed, lineNo) {
			p.matchMemberOrFunc(line, trimmed, lineNo)
		}
		p.advanceBraces(line)
	}
	return p.syms
}
