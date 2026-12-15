package search

import (
	"bytes"
	"regexp"
	"strings"
)

const (
	// astLangJava is the canonical language identifier for the Java AST extractor adapter.
	astLangJava = "java"
	// javaFileExt is the canonical file extension handled by JavaASTExtractor.
	javaFileExt = ".java"

	javaSymKindClass     = "class"
	javaSymKindInterface = "interface"
	javaSymKindRecord    = "record"
	javaSymKindEnum      = "enum"
	javaSymKindMethod    = "method"
	javaSymKindField     = "field"
	javaSymKindConst     = "const"

	// javaMaxLineBytes caps per-line regex inspection so adversarial single-line
	// inputs cannot cause pathological scanning overhead.
	javaMaxLineBytes = 64 * 1024
)

var javaExtensions = []string{javaFileExt}

var (
	// Java structural declaration matchers (precompiled at package init).
	reJavaType = regexp.MustCompile(
		`^\s*(?:@[A-Za-z_][A-Za-z0-9_.]*(?:\([^)]*\))?\s+)*(?:(?:public|protected|private|abstract|final|static|sealed|non-sealed|strictfp)\s+)*(@interface|interface|class|record|enum)\s+([A-Za-z_][A-Za-z0-9_]*)`,
	)
	reJavaMethod = regexp.MustCompile(
		`^\s*(?:@[A-Za-z_][A-Za-z0-9_.]*(?:\([^)]*\))?\s+)*(?:(?:public|protected|private|static|final|abstract|synchronized|native|default|strictfp)\s+)*(?:<[^>]+>\s+)?(?:[A-Za-z_][A-Za-z0-9_<>\[\].,?\s]*\s+)?([A-Za-z_][A-Za-z0-9_]*)\s*\(`,
	)
	reJavaField = regexp.MustCompile(
		`^\s*(?:@[A-Za-z_][A-Za-z0-9_.]*(?:\([^)]*\))?\s+)*((?:(?:public|protected|private|static|final|transient|volatile)\s+)+)(?:[A-Za-z_][A-Za-z0-9_<>\[\].,?\s]*)\s+([A-Za-z_][A-Za-z0-9_]*)\s*(?:=|;)`,
	)
)

var javaControlKeywords = map[string]bool{
	"if": true, "for": true, "while": true, "switch": true, "catch": true,
	"return": true, "else": true, "try": true, "finally": true, "do": true,
	"synchronized": true, "throw": true, "new": true, "super": true, "this": true,
	"assert": true, "class": true, "interface": true, "enum": true, "record": true,
	"case": true, "default": true, "yield": true, "when": true,
}

func init() {
	DefaultASTRegistry().Register(NewJavaASTExtractor())
}

// JavaASTExtractor is a zero-CGO ASTExtractor adapter for Java (.java) source files.
type JavaASTExtractor struct{}

// NewJavaASTExtractor constructs the built-in Java ASTExtractor adapter.
func NewJavaASTExtractor() *JavaASTExtractor {
	return &JavaASTExtractor{}
}

// Language returns the canonical language identifier ("java").
func (e *JavaASTExtractor) Language() string {
	return astLangJava
}

// Extensions returns the Java file extensions handled by this adapter.
func (e *JavaASTExtractor) Extensions() []string {
	out := make([]string, len(javaExtensions))
	copy(out, javaExtensions)
	return out
}

// Extract parses Java source bytes and returns deterministically sorted matches.
// Binary files (containing NUL bytes), oversized files, and malformed syntax
// fail closed without panicking.
func (e *JavaASTExtractor) Extract(filePath string, data []byte, opts SearchOptions) ([]Match, error) {
	if isUnsafeASTInput(data) {
		return nil, nil
	}
	lines := bytes.Split(data, []byte("\n"))
	syms := extractJavaSymbols(lines)
	return buildPolyglotMatches(filePath, lines, syms, opts)
}

// javaLexerState tracks multi-line block comment and text-block ("""...""")
// state while masking comments and string/char interiors with spaces to preserve
// exact byte/column offsets.
type javaLexerState struct {
	inBlockComment bool
	inTextBlock    bool
}

func (s *javaLexerState) scanTextBlock(raw, out []byte, i int) int {
	n := len(raw)
	if raw[i] == '\\' && i+1 < n {
		out[i], out[i+1] = ' ', ' '
		return i + 2
	}
	if isTripleQuoteAt(raw, i) {
		out[i], out[i+1], out[i+2] = '"', '"', '"'
		s.inTextBlock = false
		return i + 3
	}
	out[i] = ' '
	return i + 1
}

func (s *javaLexerState) sanitizeLine(raw []byte) string {
	return sanitizeASTLine(raw, s.stepLine)
}

func (s *javaLexerState) stepLine(raw, out []byte, i int) (int, bool) {
	if s.inBlockComment {
		return scanCStyleBlockComment(raw, out, i, &s.inBlockComment), false
	}
	if s.inTextBlock {
		return s.scanTextBlock(raw, out, i), false
	}
	if next, stop, ok := tryConsumeCStyleComment(raw, out, i, &s.inBlockComment); ok {
		return next, stop
	}

	if isTripleQuoteAt(raw, i) {
		out[i], out[i+1], out[i+2] = '"', '"', '"'
		s.inTextBlock = true
		return i + 3, false
	}

	return stepQuotedOrCopy(raw, out, i)
}

type javaTypeScope struct {
	name  string
	depth int
}

func normalizeJavaTypeKind(rawKind string) string {
	if rawKind == "@interface" {
		return javaSymKindInterface
	}
	return rawKind
}

func classifyJavaFieldKind(modifiers string) string {
	hasStatic := false
	hasFinal := false
	for _, tok := range strings.Fields(modifiers) {
		switch tok {
		case "static":
			hasStatic = true
		case "final":
			hasFinal = true
		}
	}
	if hasStatic && hasFinal {
		return javaSymKindConst
	}
	return javaSymKindField
}

func hasParenBeforeAssign(line string) bool {
	parenIdx := strings.IndexByte(line, '(')
	if parenIdx == -1 {
		return false
	}
	eqIdx := strings.IndexByte(line, '=')
	return eqIdx == -1 || parenIdx < eqIdx
}

func extractJavaSymbols(lines [][]byte) []polyglotSymbol {
	var syms []polyglotSymbol
	var lexer javaLexerState
	var stack []javaTypeScope
	pendingType := ""
	braceDepth := 0

	for i, raw := range lines {
		if len(raw) > javaMaxLineBytes {
			// Still advance block-comment/text-block state conservatively by skipping regex work.
			continue
		}
		line := lexer.sanitizeLine(raw)
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}

		lineNo := i + 1
		if strings.HasPrefix(trimmed, "package ") || strings.HasPrefix(trimmed, "import ") {
			continue
		}

		isStandaloneAnnotation := strings.HasPrefix(trimmed, "@") &&
			!strings.HasPrefix(trimmed, "@interface ") &&
			!reJavaType.MatchString(line)

		if !isStandaloneAnnotation {
			if m := reJavaType.FindStringSubmatchIndex(line); m != nil {
				rawKind := line[m[2]:m[3]]
				name := line[m[4]:m[5]]
				syms = append(syms, polyglotSymbol{
					Kind:   normalizeJavaTypeKind(rawKind),
					Name:   name,
					Line:   lineNo,
					Column: m[4] + 1,
				})
				if strings.Contains(line, "{") {
					stack = append(stack, javaTypeScope{name: name, depth: braceDepth + 1})
					pendingType = ""
				} else if !strings.HasSuffix(trimmed, ";") {
					pendingType = name
				}
			} else if len(stack) > 0 && braceDepth == stack[len(stack)-1].depth {
				enclosing := stack[len(stack)-1].name
				if hasParenBeforeAssign(line) {
					if m := reJavaMethod.FindStringSubmatchIndex(line); m != nil {
						name := line[m[2]:m[3]]
						if !javaControlKeywords[name] {
							syms = append(syms, polyglotSymbol{
								Kind:     javaSymKindMethod,
								Name:     name,
								Receiver: enclosing,
								Line:     lineNo,
								Column:   m[2] + 1,
							})
						}
					}
				} else if m := reJavaField.FindStringSubmatchIndex(line); m != nil {
					modifiers := line[m[2]:m[3]]
					name := line[m[4]:m[5]]
					if !javaControlKeywords[name] {
						syms = append(syms, polyglotSymbol{
							Kind:     classifyJavaFieldKind(modifiers),
							Name:     name,
							Receiver: enclosing,
							Line:     lineNo,
							Column:   m[4] + 1,
						})
					}
				}
			}
		}

		if pendingType != "" && strings.Contains(line, "{") {
			stack = append(stack, javaTypeScope{name: pendingType, depth: braceDepth + 1})
			pendingType = ""
		}

		braceDepth += strings.Count(line, "{") - strings.Count(line, "}")
		if braceDepth < 0 {
			braceDepth = 0
		}
		for len(stack) > 0 && braceDepth < stack[len(stack)-1].depth {
			stack = stack[:len(stack)-1]
		}
	}
	return syms
}
