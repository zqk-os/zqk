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

func (s *csharpLexerState) sanitizeLine(raw []byte) string {
	n := len(raw)
	if n == 0 {
		return ""
	}
	out := make([]byte, n)
	for i := 0; i < n; {
		if s.inBlockComment {
			if raw[i] == '*' && i+1 < n && raw[i+1] == '/' {
				out[i] = ' '
				out[i+1] = ' '
				s.inBlockComment = false
				i += 2
				continue
			}
			out[i] = ' '
			i++
			continue
		}

		if s.inVerbatimString {
			if raw[i] == '"' {
				if i+1 < n && raw[i+1] == '"' {
					// Escaped quote inside verbatim string ("").
					out[i] = ' '
					out[i+1] = ' '
					i += 2
					continue
				}
				out[i] = '"'
				s.inVerbatimString = false
				i++
				continue
			}
			out[i] = ' '
			i++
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
			quote := ch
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
					i++
					break
				}
				out[i] = ' '
				i++
			}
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

func extractCSharpSymbols(lines [][]byte) []polyglotSymbol {
	var syms []polyglotSymbol
	var lexer csharpLexerState
	var stack []csharpTypeScope
	pendingName := ""
	pendingKind := ""
	braceDepth := 0

	for i, raw := range lines {
		if len(raw) > csharpMaxLineBytes {
			continue
		}
		line := lexer.sanitizeLine(raw)
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		if strings.HasPrefix(trimmed, "[") || strings.HasPrefix(trimmed, "#") ||
			strings.HasPrefix(trimmed, "using ") || strings.HasPrefix(trimmed, "namespace ") {
			// Advance braces in case a namespace or preprocessor line contains braces.
			braceDepth += strings.Count(line, "{") - strings.Count(line, "}")
			if braceDepth < 0 {
				braceDepth = 0
			}
			continue
		}

		lineNo := i + 1
		enclosing := ""
		enclosingKind := ""
		atMemberDepth := false
		if len(stack) > 0 {
			top := stack[len(stack)-1]
			if braceDepth == top.depth {
				enclosing = top.name
				enclosingKind = top.kind
				atMemberDepth = true
			}
		}

		if m := reCSharpDelegate.FindStringSubmatchIndex(line); m != nil {
			name := line[m[2]:m[3]]
			if !csharpControlKeywords[name] {
				syms = append(syms, polyglotSymbol{
					Kind:     csharpSymKindDelegate,
					Name:     name,
					Receiver: enclosing,
					Line:     lineNo,
					Column:   m[2] + 1,
				})
			}
		} else if m := reCSharpType.FindStringSubmatchIndex(line); m != nil {
			rawKind := line[m[2]:m[3]]
			name := line[m[4]:m[5]]
			kind := normalizeCSharpKind(rawKind)
			syms = append(syms, polyglotSymbol{
				Kind:   kind,
				Name:   name,
				Line:   lineNo,
				Column: m[4] + 1,
			})
			if strings.Contains(line, "{") {
				stack = append(stack, csharpTypeScope{name: name, kind: kind, depth: braceDepth + 1})
				pendingName = ""
				pendingKind = ""
			} else if !strings.HasSuffix(trimmed, ";") {
				pendingName = name
				pendingKind = kind
			}
		} else if atMemberDepth && enclosingKind != csharpSymKindEnum {
			if m := reCSharpMethod.FindStringSubmatchIndex(line); m != nil && hasParenBeforeAssign(line) {
				name := line[m[2]:m[3]]
				if !csharpControlKeywords[name] {
					syms = append(syms, polyglotSymbol{
						Kind:     csharpSymKindMethod,
						Name:     name,
						Receiver: enclosing,
						Line:     lineNo,
						Column:   m[2] + 1,
					})
				}
			} else if enclosingKind == csharpSymKindInterface && hasParenBeforeAssign(line) {
				if m := reCSharpInterfaceMethod.FindStringSubmatchIndex(line); m != nil {
					name := line[m[2]:m[3]]
					if !csharpControlKeywords[name] {
						syms = append(syms, polyglotSymbol{
							Kind:     csharpSymKindMethod,
							Name:     name,
							Receiver: enclosing,
							Line:     lineNo,
							Column:   m[2] + 1,
						})
					}
				}
			} else if !strings.Contains(line, "(") {
				if m := reCSharpProperty.FindStringSubmatchIndex(line); m != nil {
					name := line[m[2]:m[3]]
					if !csharpControlKeywords[name] {
						syms = append(syms, polyglotSymbol{
							Kind:     csharpSymKindProperty,
							Name:     name,
							Receiver: enclosing,
							Line:     lineNo,
							Column:   m[2] + 1,
						})
					}
				}
			}
		}

		if pendingName != "" && strings.Contains(line, "{") {
			stack = append(stack, csharpTypeScope{name: pendingName, kind: pendingKind, depth: braceDepth + 1})
			pendingName = ""
			pendingKind = ""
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
