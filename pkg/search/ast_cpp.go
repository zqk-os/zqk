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

		if s.inRawString {
			if len(s.rawStringEnd) > 0 && bytes.HasPrefix(raw[i:], s.rawStringEnd) {
				endLen := len(s.rawStringEnd)
				for j := 0; j < endLen-1; j++ {
					out[i+j] = ' '
				}
				out[i+endLen-1] = '"'
				s.inRawString = false
				s.rawStringEnd = nil
				i += endLen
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

type cppScopeFrame struct {
	name  string
	depth int
}

func extractCCppSymbols(lines [][]byte) []polyglotSymbol {
	var syms []polyglotSymbol
	var lexer cppLexerState
	var classStack []cppScopeFrame
	var nsDepths []int
	braceDepth := 0
	pendingClass := ""
	pendingNamespace := false
	pendingTypedefKind := ""

	for i, raw := range lines {
		line := lexer.sanitizeLine(raw)
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}

		lineNo := i + 1
		if strings.HasPrefix(trimmed, "typedef struct") {
			if !strings.HasSuffix(trimmed, ";") {
				pendingTypedefKind = cppSymKindStruct
			}
		} else if strings.HasPrefix(trimmed, "typedef union") {
			if !strings.HasSuffix(trimmed, ";") {
				pendingTypedefKind = cppSymKindUnion
			}
		} else if strings.HasPrefix(trimmed, "typedef enum") {
			if !strings.HasSuffix(trimmed, ";") {
				pendingTypedefKind = cppSymKindEnum
			}
		}

		if pendingTypedefKind != "" {
			if m := reCppTypedefAlias.FindStringSubmatchIndex(line); m != nil {
				syms = append(syms, polyglotSymbol{
					Kind:   pendingTypedefKind,
					Name:   line[m[2]:m[3]],
					Line:   lineNo,
					Column: m[2] + 1,
				})
				pendingTypedefKind = ""
			}
		}

		matchedDecl := false
		if m := reCppNamespace.FindStringSubmatchIndex(line); m != nil && !strings.Contains(line, "=") {
			name := line[m[2]:m[3]]
			syms = append(syms, polyglotSymbol{
				Kind:   cppSymKindNamespace,
				Name:   name,
				Line:   lineNo,
				Column: m[2] + 1,
			})
			if strings.Contains(line, "{") {
				if strings.Count(line, "{") > strings.Count(line, "}") {
					nsDepths = append(nsDepths, braceDepth+1)
				}
				pendingNamespace = false
			} else if !strings.HasSuffix(trimmed, ";") {
				pendingNamespace = true
			}
			matchedDecl = true
		} else if strings.HasPrefix(trimmed, "namespace") && strings.Contains(trimmed, "{") && !strings.Contains(trimmed, "}") {
			nsDepths = append(nsDepths, braceDepth+1)
			matchedDecl = true
		} else if m := reCppEnum.FindStringSubmatchIndex(line); m != nil && (!strings.HasSuffix(trimmed, ";") || strings.Contains(line, "{")) {
			syms = append(syms, polyglotSymbol{
				Kind:   cppSymKindEnum,
				Name:   line[m[2]:m[3]],
				Line:   lineNo,
				Column: m[2] + 1,
			})
			matchedDecl = true
		} else if m := reCppClassStruct.FindStringSubmatchIndex(line); m != nil && (!strings.HasSuffix(trimmed, ";") || strings.Contains(line, "{")) {
			kind := line[m[2]:m[3]]
			name := line[m[4]:m[5]]
			syms = append(syms, polyglotSymbol{
				Kind:   kind,
				Name:   name,
				Line:   lineNo,
				Column: m[4] + 1,
			})
			if strings.Contains(line, "{") {
				if strings.Count(line, "{") > strings.Count(line, "}") {
					classStack = append(classStack, cppScopeFrame{name: name, depth: braceDepth + 1})
				}
				pendingClass = ""
			} else {
				pendingClass = name
			}
			matchedDecl = true
		} else if strings.HasPrefix(trimmed, "typedef ") &&
			!strings.HasPrefix(trimmed, "typedef struct") &&
			!strings.HasPrefix(trimmed, "typedef union") &&
			!strings.HasPrefix(trimmed, "typedef enum") {
			if m := reCppTypedefFnPtr.FindStringSubmatchIndex(line); m != nil {
				syms = append(syms, polyglotSymbol{
					Kind:   cppSymKindTypedef,
					Name:   line[m[2]:m[3]],
					Line:   lineNo,
					Column: m[2] + 1,
				})
				matchedDecl = true
			} else if m := reCppTypedefSimple.FindStringSubmatchIndex(line); m != nil {
				syms = append(syms, polyglotSymbol{
					Kind:   cppSymKindTypedef,
					Name:   line[m[2]:m[3]],
					Line:   lineNo,
					Column: m[2] + 1,
				})
				matchedDecl = true
			}
		} else if m := reCppOutOfLine.FindStringSubmatchIndex(line); m != nil && !strings.HasSuffix(trimmed, ";") {
			recv := line[m[2]:m[3]]
			name := line[m[4]:m[5]]
			if !cCppControlKeywords[name] && recv != "std" {
				syms = append(syms, polyglotSymbol{
					Kind:     cppSymKindMethod,
					Name:     name,
					Receiver: recv,
					Line:     lineNo,
					Column:   m[4] + 1,
				})
				matchedDecl = true
			}
		}

		if !matchedDecl && len(classStack) > 0 && braceDepth == classStack[len(classStack)-1].depth {
			if !strings.HasSuffix(trimmed, ":") && !strings.HasPrefix(trimmed, "using ") && !strings.HasPrefix(trimmed, "typedef ") {
				if m := reCppMethodInCls.FindStringSubmatchIndex(line); m != nil {
					name := line[m[2]:m[3]]
					if !cCppControlKeywords[name] {
						syms = append(syms, polyglotSymbol{
							Kind:     cppSymKindMethod,
							Name:     name,
							Receiver: classStack[len(classStack)-1].name,
							Line:     lineNo,
							Column:   m[2] + 1,
						})
						matchedDecl = true
					}
				}
			}
		}

		topLevelDepth := 0
		if len(nsDepths) > 0 {
			topLevelDepth = nsDepths[len(nsDepths)-1]
		}
		if !matchedDecl && len(classStack) == 0 && braceDepth == topLevelDepth {
			if strings.Contains(line, "{") || !strings.HasSuffix(trimmed, ";") {
				if m := reCppFunc.FindStringSubmatchIndex(line); m != nil {
					name := line[m[2]:m[3]]
					if !cCppControlKeywords[name] {
						syms = append(syms, polyglotSymbol{
							Kind:   cppSymKindFunc,
							Name:   name,
							Line:   lineNo,
							Column: m[2] + 1,
						})
					}
				}
			}
		}

		if pendingClass != "" && strings.Contains(line, "{") {
			if strings.Count(line, "{") > strings.Count(line, "}") {
				classStack = append(classStack, cppScopeFrame{name: pendingClass, depth: braceDepth + 1})
			}
			pendingClass = ""
		}
		if pendingNamespace && strings.Contains(line, "{") {
			if strings.Count(line, "{") > strings.Count(line, "}") {
				nsDepths = append(nsDepths, braceDepth+1)
			}
			pendingNamespace = false
		}

		braceDepth += strings.Count(line, "{") - strings.Count(line, "}")
		if braceDepth < 0 {
			braceDepth = 0
		}
		for len(classStack) > 0 && braceDepth < classStack[len(classStack)-1].depth {
			classStack = classStack[:len(classStack)-1]
		}
		for len(nsDepths) > 0 && braceDepth < nsDepths[len(nsDepths)-1] {
			nsDepths = nsDepths[:len(nsDepths)-1]
		}
	}
	return syms
}
