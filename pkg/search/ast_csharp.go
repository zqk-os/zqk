package search

import (
	"bytes"
	"regexp"
	"strings"
)

const (
	// astLangCSharp is the canonical language identifier for the C# AST extractor adapter.
	astLangCSharp = "csharp"
	// csharpFileExt is the canonical file extension handled by CSharpASTExtractor.
	csharpFileExt = ".cs"

	csharpSymKindClass     = "class"
	csharpSymKindStruct    = "struct"
	csharpSymKindInterface = "interface"
	csharpSymKindEnum      = "enum"
	csharpSymKindMethod    = "method"
	csharpSymKindProperty  = "property"
	csharpSymKindDelegate  = "delegate"

	// csharpMaxLineBytes caps per-line regex inspection so adversarial single-line
	// inputs cannot cause pathological scanning overhead.
	csharpMaxLineBytes = 64 * 1024
)

var csharpExtensions = []string{csharpFileExt}

var (
	// C# structural declaration matchers (precompiled at package init).
	reCSharpType = regexp.MustCompile(
		`^\s*(?:(?:public|private|protected|internal|abstract|sealed|static|partial|readonly|ref|file|unsafe|new)\s+)*(record\s+struct|record\s+class|class|struct|interface|record|enum)\s+([A-Za-z_][A-Za-z0-9_]*)`,
	)
	reCSharpDelegate = regexp.MustCompile(
		`^\s*(?:(?:public|private|protected|internal|new|unsafe)\s+)*delegate\s+[A-Za-z_][A-Za-z0-9_<>,?\[\].\s]*\s+([A-Za-z_][A-Za-z0-9_]*)\s*(?:<[^>]+>)?\s*\(`,
	)
	reCSharpMethod = regexp.MustCompile(
		`^\s*(?:(?:public|private|protected|internal|static|virtual|override|abstract|sealed|async|extern|unsafe|new|partial)\s+)+(?:[A-Za-z_][A-Za-z0-9_<>,?\[\].\s]*\s+)?([A-Za-z_][A-Za-z0-9_]*)\s*(?:<[^>]+>)?\s*\(`,
	)
	reCSharpInterfaceMethod = regexp.MustCompile(
		`^\s*(?:(?:new|static|virtual|abstract|async)\s+)*[A-Za-z_][A-Za-z0-9_<>,?\[\].]+\s+([A-Za-z_][A-Za-z0-9_]*)\s*(?:<[^>]+>)?\s*\(`,
	)
	reCSharpProperty = regexp.MustCompile(
		`^\s*(?:(?:public|private|protected|internal|static|virtual|override|abstract|sealed|readonly|required|new|extern|unsafe)\s+)+[A-Za-z_][A-Za-z0-9_<>,?\[\].\s]*\s+([A-Za-z_][A-Za-z0-9_]*)\s*(?:\{|=>)`,
	)
)

var csharpControlKeywords = map[string]bool{
	"if": true, "for": true, "foreach": true, "while": true, "switch": true,
	"catch": true, "lock": true, "using": true, "fixed": true, "return": true,
	"throw": true, "new": true, "nameof": true, "typeof": true, "sizeof": true,
	"when": true, "else": true, "try": true, "finally": true, "do": true,
	"get": true, "set": true, "init": true, "add": true, "remove": true,
	"where": true, "namespace": true, "delegate": true,
}

func init() {
	DefaultASTRegistry().Register(NewCSharpASTExtractor())
}

// CSharpASTExtractor is a zero-CGO ASTExtractor adapter for C# (.cs) source files.
type CSharpASTExtractor struct{}

// NewCSharpASTExtractor constructs the built-in C# ASTExtractor adapter.
func NewCSharpASTExtractor() *CSharpASTExtractor {
	return &CSharpASTExtractor{}
}

// Language returns the canonical language identifier ("csharp").
func (e *CSharpASTExtractor) Language() string {
	return astLangCSharp
}

// Extensions returns the C# file extensions handled by this adapter.
func (e *CSharpASTExtractor) Extensions() []string {
	out := make([]string, len(csharpExtensions))
	copy(out, csharpExtensions)
	return out
}

// Extract parses C# source bytes and returns deterministically sorted matches.
// Binary files (containing NUL bytes), oversized files, and malformed syntax
// fail closed without panicking.
func (e *CSharpASTExtractor) Extract(filePath string, data []byte, opts SearchOptions) ([]Match, error) {
	if isUnsafeASTInput(data) {
		return nil, nil
	}
	lines := bytes.Split(data, []byte("\n"))
	syms := extractCSharpSymbols(lines)
	return buildPolyglotMatches(filePath, lines, syms, opts)
}

// csharpLexerState tracks multi-line block comments and verbatim strings (@"...")
// while masking comments and string/char interiors with spaces to preserve exact
// byte/column offsets.
type csharpLexerState struct {
	inBlockComment   bool
	inVerbatimString bool
}

func (s *csharpLexerState) scanBlockComment(raw, out []byte, i int) int {
	if raw[i] == '*' && i+1 < len(raw) && raw[i+1] == '/' {
		out[i] = ' '
		out[i+1] = ' '
		s.inBlockComment = false
		return i + 2
	}
	out[i] = ' '
	return i + 1
}

func (s *csharpLexerState) scanVerbatimString(raw, out []byte, i int) int {
	if raw[i] == '"' {
		if i+1 < len(raw) && raw[i+1] == '"' {
			// Escaped quote inside verbatim string ("").
			out[i] = ' '
			out[i+1] = ' '
			return i + 2
		}
		out[i] = '"'
		s.inVerbatimString = false
		return i + 1
	}
	out[i] = ' '
	return i + 1
}

func consumeCSharpQuotedLiteral(raw, out []byte, i int) int {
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

func (s *csharpLexerState) sanitizeLine(raw []byte) string {
	n := len(raw)
	if n == 0 {
		return ""
	}
	out := make([]byte, n)
	for i := 0; i < n; {
		if s.inBlockComment {
			i = s.scanBlockComment(raw, out, i)
			continue
		}
		if s.inVerbatimString {
			i = s.scanVerbatimString(raw, out, i)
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

		// Verbatim strings: @"...", $@"...", @$"..."
		if ch == '@' && i+1 < n && raw[i+1] == '"' {
			out[i] = '@'
			out[i+1] = '"'
			s.inVerbatimString = true
			i += 2
			continue
		}
		if (ch == '$' && i+2 < n && raw[i+1] == '@' && raw[i+2] == '"') ||
			(ch == '@' && i+2 < n && raw[i+1] == '$' && raw[i+2] == '"') {
			out[i] = ch
			out[i+1] = raw[i+1]
			out[i+2] = '"'
			s.inVerbatimString = true
			i += 3
			continue
		}

		if ch == '"' || ch == '\'' {
			i = consumeCSharpQuotedLiteral(raw, out, i)
			continue
		}

		out[i] = ch
		i++
	}
	return string(out)
}

type csharpTypeScope struct {
	name  string
	kind  string
	depth int
}

func normalizeCSharpKind(rawKind string) string {
	fields := strings.Fields(rawKind)
	if len(fields) == 2 && fields[0] == "record" {
		if fields[1] == "struct" {
			return csharpSymKindStruct
		}
		return csharpSymKindClass
	}
	if rawKind == "record" {
		return csharpSymKindClass
	}
	return rawKind
}

type csharpSymbolParser struct {
	syms        []polyglotSymbol
	lexer       csharpLexerState
	stack       []csharpTypeScope
	pendingName string
	pendingKind string
	braceDepth  int
}

func isCSharpDirectiveLine(trimmed string) bool {
	return strings.HasPrefix(trimmed, "[") || strings.HasPrefix(trimmed, "#") ||
		strings.HasPrefix(trimmed, "using ") || strings.HasPrefix(trimmed, "namespace ")
}

func (p *csharpSymbolParser) advanceBraceDepth(line string) {
	p.braceDepth += strings.Count(line, "{") - strings.Count(line, "}")
	if p.braceDepth < 0 {
		p.braceDepth = 0
	}
}

func (p *csharpSymbolParser) enclosingScope() (name, kind string, atMemberDepth bool) {
	if len(p.stack) == 0 {
		return "", "", false
	}
	top := p.stack[len(p.stack)-1]
	if p.braceDepth != top.depth {
		return "", "", false
	}
	return top.name, top.kind, true
}

func (p *csharpSymbolParser) emitIfNotKeyword(kind, name, receiver string, lineNo, col int) {
	if csharpControlKeywords[name] {
		return
	}
	p.syms = append(p.syms, polyglotSymbol{
		Kind:     kind,
		Name:     name,
		Receiver: receiver,
		Line:     lineNo,
		Column:   col,
	})
}

func (p *csharpSymbolParser) matchMember(line, enclosing, enclosingKind string, lineNo int) {
	if enclosingKind == csharpSymKindEnum {
		return
	}
	if hasParenBeforeAssign(line) {
		if m := reCSharpMethod.FindStringSubmatchIndex(line); m != nil {
			p.emitIfNotKeyword(csharpSymKindMethod, line[m[2]:m[3]], enclosing, lineNo, m[2]+1)
			return
		}
		if enclosingKind == csharpSymKindInterface {
			if m := reCSharpInterfaceMethod.FindStringSubmatchIndex(line); m != nil {
				p.emitIfNotKeyword(csharpSymKindMethod, line[m[2]:m[3]], enclosing, lineNo, m[2]+1)
			}
		}
		return
	}
	if !strings.Contains(line, "(") {
		if m := reCSharpProperty.FindStringSubmatchIndex(line); m != nil {
			p.emitIfNotKeyword(csharpSymKindProperty, line[m[2]:m[3]], enclosing, lineNo, m[2]+1)
		}
	}
}

func (p *csharpSymbolParser) matchLine(line, trimmed, enclosing, enclosingKind string, atMemberDepth bool, lineNo int) {
	if m := reCSharpDelegate.FindStringSubmatchIndex(line); m != nil {
		p.emitIfNotKeyword(csharpSymKindDelegate, line[m[2]:m[3]], enclosing, lineNo, m[2]+1)
		return
	}
	if m := reCSharpType.FindStringSubmatchIndex(line); m != nil {
		kind := normalizeCSharpKind(line[m[2]:m[3]])
		name := line[m[4]:m[5]]
		p.syms = append(p.syms, polyglotSymbol{
			Kind:   kind,
			Name:   name,
			Line:   lineNo,
			Column: m[4] + 1,
		})
		if strings.Contains(line, "{") {
			p.stack = append(p.stack, csharpTypeScope{name: name, kind: kind, depth: p.braceDepth + 1})
			p.pendingName = ""
			p.pendingKind = ""
		} else if !strings.HasSuffix(trimmed, ";") {
			p.pendingName = name
			p.pendingKind = kind
		}
		return
	}
	if atMemberDepth {
		p.matchMember(line, enclosing, enclosingKind, lineNo)
	}
}

func extractCSharpSymbols(lines [][]byte) []polyglotSymbol {
	var p csharpSymbolParser
	for i, raw := range lines {
		if len(raw) > csharpMaxLineBytes {
			continue
		}
		line := p.lexer.sanitizeLine(raw)
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		if isCSharpDirectiveLine(trimmed) {
			// Advance braces in case a namespace or preprocessor line contains braces.
			p.advanceBraceDepth(line)
			continue
		}

		enclosing, enclosingKind, atMemberDepth := p.enclosingScope()
		p.matchLine(line, trimmed, enclosing, enclosingKind, atMemberDepth, i+1)

		if p.pendingName != "" && strings.Contains(line, "{") {
			p.stack = append(p.stack, csharpTypeScope{name: p.pendingName, kind: p.pendingKind, depth: p.braceDepth + 1})
			p.pendingName = ""
			p.pendingKind = ""
		}

		p.advanceBraceDepth(line)
		for len(p.stack) > 0 && p.braceDepth < p.stack[len(p.stack)-1].depth {
			p.stack = p.stack[:len(p.stack)-1]
		}
	}
	return p.syms
}
