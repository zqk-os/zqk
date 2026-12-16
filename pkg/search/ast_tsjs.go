package search

import (
	"bytes"
	"regexp"
	"strings"
)

const (
	tsSymKindClass     = "class"
	tsSymKindInterface = "interface"
	tsSymKindType      = "type"
	tsSymKindEnum      = "enum"
	tsSymKindFunc      = "func"
	tsSymKindMethod    = "method"

	tsTokenOpenBrace      = "{"
	tsTokenCloseBrace     = "}"
	tsTokenSemicolon      = ";"
	tsTokenCallTerminator = ");"
)

var tsJSExtensions = []string{".ts", ".tsx", ".js", ".jsx", ".mjs", ".cjs"}

var (
	// TypeScript / JavaScript structural declaration matchers (precompiled at package init).
	reTSClass     = regexp.MustCompile(`^\s*(?:export\s+(?:default\s+)?)?(?:declare\s+)?(?:abstract\s+)?class\s+([A-Za-z_$][A-Za-z0-9_$]*)`)
	reTSInterface = regexp.MustCompile(`^\s*(?:export\s+(?:default\s+)?)?(?:declare\s+)?interface\s+([A-Za-z_$][A-Za-z0-9_$]*)`)
	reTSType      = regexp.MustCompile(`^\s*(?:export\s+)?(?:declare\s+)?type\s+([A-Za-z_$][A-Za-z0-9_$]*)\s*(?:<[^>]*>)?\s*=`)
	reTSEnum      = regexp.MustCompile(`^\s*(?:export\s+)?(?:declare\s+)?(?:const\s+)?enum\s+([A-Za-z_$][A-Za-z0-9_$]*)`)
	reTSFunc      = regexp.MustCompile(`^\s*(?:export\s+(?:default\s+)?)?(?:declare\s+)?(?:async\s+)?function\s*\*?\s*([A-Za-z_$][A-Za-z0-9_$]*)\s*(?:<[^>]*>)?\s*\(`)
	reTSArrowFn   = regexp.MustCompile(`^\s*(?:export\s+)?(?:const|let|var)\s+([A-Za-z_$][A-Za-z0-9_$]*)(?:\s*:\s*[^=]+)?\s*=\s*(?:async\s+)?(?:\([^)]*\)|[A-Za-z_$][A-Za-z0-9_$]*)\s*(?::\s*[^=]+)?=>`)
	reTSFuncExpr  = regexp.MustCompile(`^\s*(?:export\s+)?(?:const|let|var)\s+([A-Za-z_$][A-Za-z0-9_$]*)(?:\s*:\s*[^=]+)?\s*=\s*(?:async\s+)?function\s*\*?\s*(?:[A-Za-z_$][A-Za-z0-9_$]*)?\s*(?:<[^>]*>)?\s*\(`)
	reTSMethod    = regexp.MustCompile(`^\s+(?:(?:public|private|protected|static|readonly|override|abstract|async|get|set)\s+)*([A-Za-z_$][A-Za-z0-9_$]*)\s*(?:<[^>]*>)?\s*\([^)]*\)\s*(?::\s*[^{]+)?\{`)
)

var tsMethodKeywords = map[string]bool{
	"if": true, "for": true, "while": true, "switch": true, "catch": true,
	"return": true, "else": true, "try": true, "finally": true, "do": true,
	"function": true, "class": true, "interface": true, "type": true,
	"enum": true, "new": true, "super": true, "throw": true,
}

// TypeScriptJSExtractor is a zero-dependency ASTExtractor adapter for
// TypeScript and JavaScript (.ts, .tsx, .js, .jsx, .mjs, .cjs).
type TypeScriptJSExtractor struct{}

// NewTypeScriptJSExtractor constructs the built-in TypeScript/JavaScript ASTExtractor adapter.
func NewTypeScriptJSExtractor() *TypeScriptJSExtractor {
	return &TypeScriptJSExtractor{}
}

// Language returns the canonical language identifier ("typescript").
func (e *TypeScriptJSExtractor) Language() string {
	return astLangTypeScript
}

// Extensions returns the TypeScript and JavaScript extensions handled by this adapter.
func (e *TypeScriptJSExtractor) Extensions() []string {
	out := make([]string, len(tsJSExtensions))
	copy(out, tsJSExtensions)
	return out
}

// Extract parses data for filePath and returns deterministically sorted matches.
// Binary files (containing NUL bytes), oversized files, and malformed syntax
// fail closed without panicking.
func (e *TypeScriptJSExtractor) Extract(filePath string, data []byte, opts SearchOptions) ([]Match, error) {
	if isUnsafeASTInput(data) {
		return nil, nil
	}
	lines := bytes.Split(data, []byte("\n"))
	syms := extractTypeScriptJSSymbols(lines)
	return buildPolyglotMatches(filePath, lines, syms, opts)
}

// tsJSLexerState tracks multi-line comment and template literal state while
// masking comments and string interiors with spaces to preserve exact byte/column offsets.
type tsJSLexerState struct {
	inBlockComment    bool
	inTemplateLiteral bool
}

func (s *tsJSLexerState) scanTemplateLiteral(raw, out []byte, i int) int {
	if raw[i] == '\\' && i+1 < len(raw) {
		out[i], out[i+1] = ' ', ' '
		return i + 2
	}
	if raw[i] == '`' {
		out[i] = '`'
		s.inTemplateLiteral = false
		return i + 1
	}
	out[i] = ' '
	return i + 1
}

// LineSanitizer strips comments and string/template bodies line-by-line while
// preserving exact byte and column offsets.
type LineSanitizer interface {
	SanitizeLine(raw []byte) string
}

// NewTypeScriptJSLineSanitizer returns a stateful LineSanitizer for TypeScript and JavaScript sources.
func NewTypeScriptJSLineSanitizer() LineSanitizer {
	return &tsJSLexerState{}
}

// SanitizeLine strips comments and string/template bodies from raw while preserving exact byte offsets.
func (s *tsJSLexerState) SanitizeLine(raw []byte) string {
	return s.sanitizeLine(raw)
}

// sanitizeLine strips single-line comments, multi-line block comments, quoted
// strings, and template literal bodies while preserving exact byte offsets so
// regex match indices map 1:1 to source columns and braces inside strings or
// comments never corrupt scope tracking.
func (s *tsJSLexerState) sanitizeLine(raw []byte) string {
	return sanitizeASTLine(raw, s.stepLine)
}

func (s *tsJSLexerState) stepLine(raw, out []byte, i int) (int, bool) {
	if s.inBlockComment {
		return scanCStyleBlockComment(raw, out, i, &s.inBlockComment), false
	}
	if s.inTemplateLiteral {
		return s.scanTemplateLiteral(raw, out, i), false
	}
	if next, stop, ok := tryConsumeCStyleComment(raw, out, i, &s.inBlockComment); ok {
		return next, stop
	}

	ch := raw[i]
	if ch == '"' || ch == '\'' {
		return consumeCStyleQuotedLiteral(raw, out, i), false
	}
	if ch == '`' {
		out[i] = '`'
		s.inTemplateLiteral = true
		return i + 1, false
	}

	out[i] = ch
	return i + 1, false
}

// tsDeclMatcher pairs a declaration regex with its resulting symbol kind and an
// optional substring guard that suppresses false positives (e.g. parenthesized calls).
type tsDeclMatcher struct {
	re         *regexp.Regexp
	kind       string
	excludeSub string
}

var tsDeclMatchers = []tsDeclMatcher{
	{re: reTSInterface, kind: tsSymKindInterface},
	{re: reTSType, kind: tsSymKindType},
	{re: reTSEnum, kind: tsSymKindEnum},
	{re: reTSFunc, kind: tsSymKindFunc},
	{re: reTSReactWrapper, kind: tsSymKindFunc},
	{re: reTSArrowFn, kind: tsSymKindFunc},
	{re: reTSFuncExpr, kind: tsSymKindFunc},
	{re: reTSMultiArrowFn, kind: tsSymKindFunc, excludeSub: tsTokenCallTerminator},
}

type tsClassScope struct {
	name  string
	depth int
}

// matchTSNonClassSymbol matches non-class TS/JS declarations and class methods
// at the current scope depth while filtering control-flow keywords.
func matchTSNonClassSymbol(line string, lineNo int, classStack []tsClassScope, braceDepth int) (polyglotSymbol, bool) {
	for _, rule := range tsDeclMatchers {
		if rule.excludeSub != "" && strings.Contains(line, rule.excludeSub) {
			continue
		}
		if m := rule.re.FindStringSubmatchIndex(line); m != nil {
			return polyglotSymbol{
				Kind:   rule.kind,
				Name:   line[m[2]:m[3]],
				Line:   lineNo,
				Column: m[2] + 1,
			}, true
		}
	}
	if len(classStack) == 0 || braceDepth != classStack[len(classStack)-1].depth {
		return polyglotSymbol{}, false
	}
	m := reTSMethod.FindStringSubmatchIndex(line)
	if m == nil {
		return polyglotSymbol{}, false
	}
	name := line[m[2]:m[3]]
	if tsMethodKeywords[name] {
		return polyglotSymbol{}, false
	}
	return polyglotSymbol{
		Kind:     tsSymKindMethod,
		Name:     name,
		Receiver: classStack[len(classStack)-1].name,
		Line:     lineNo,
		Column:   m[2] + 1,
	}, true
}

func extractTypeScriptJSSymbols(lines [][]byte) []polyglotSymbol {
	var syms []polyglotSymbol
	var lexer tsJSLexerState
	var classStack []tsClassScope
	pendingClass := ""
	braceDepth := 0

	for i, raw := range lines {
		line := lexer.sanitizeLine(raw)
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}

		lineNo := i + 1
		if m := reTSClass.FindStringSubmatchIndex(line); m != nil {
			name := line[m[2]:m[3]]
			syms = append(syms, polyglotSymbol{Kind: tsSymKindClass, Name: name, Line: lineNo, Column: m[2] + 1})
			if strings.Contains(line, tsTokenOpenBrace) {
				classStack = append(classStack, tsClassScope{name: name, depth: braceDepth + 1})
				pendingClass = ""
			} else if !strings.HasSuffix(trimmed, tsTokenSemicolon) {
				pendingClass = name
			}
		} else if sym, ok := matchTSNonClassSymbol(line, lineNo, classStack, braceDepth); ok {
			syms = append(syms, sym)
		}

		if pendingClass != "" && strings.Contains(line, tsTokenOpenBrace) {
			classStack = append(classStack, tsClassScope{name: pendingClass, depth: braceDepth + 1})
			pendingClass = ""
		}

		braceDepth += strings.Count(line, tsTokenOpenBrace) - strings.Count(line, tsTokenCloseBrace)
		if braceDepth < 0 {
			braceDepth = 0
		}
		for len(classStack) > 0 && braceDepth < classStack[len(classStack)-1].depth {
			classStack = classStack[:len(classStack)-1]
		}
	}
	return syms
}
