package search

import (
	"bytes"
	"regexp"
	"strings"
)

const (
	rustSymKindStruct = "struct"
	rustSymKindEnum   = "enum"
	rustSymKindTrait  = "trait"
	rustSymKindType   = "type"
	rustSymKindFunc   = "func"
	rustSymKindMethod = "method"
)

var rustExtensions = []string{".rs"}

var (
	// Rust structural declaration matchers (precompiled at package init).
	reRustStruct = regexp.MustCompile(`^\s*(?:pub(?:\([^)]*\))?\s+)?struct\s+([A-Za-z_][A-Za-z0-9_]*)`)
	reRustEnum   = regexp.MustCompile(`^\s*(?:pub(?:\([^)]*\))?\s+)?enum\s+([A-Za-z_][A-Za-z0-9_]*)`)
	reRustTrait  = regexp.MustCompile(`^\s*(?:pub(?:\([^)]*\))?\s+)?(?:unsafe\s+)?trait\s+([A-Za-z_][A-Za-z0-9_]*)`)
	reRustType   = regexp.MustCompile(`^\s*(?:pub(?:\([^)]*\))?\s+)?type\s+([A-Za-z_][A-Za-z0-9_]*)`)
	reRustImpl   = regexp.MustCompile(`^\s*(?:unsafe\s+)?impl(?:<[^>]*>)?\s+(?:[A-Za-z_][A-Za-z0-9_:<>]*\s+for\s+)?([A-Za-z_][A-Za-z0-9_]*)`)
	reRustFn     = regexp.MustCompile(`^\s*(?:pub(?:\([^)]*\))?\s+)?(?:const\s+)?(?:async\s+)?(?:unsafe\s+)?(?:extern\s+"[^"]*"\s+)?fn\s+([A-Za-z_][A-Za-z0-9_]*)`)
)

func init() {
	DefaultASTRegistry().Register(NewRustASTExtractor())
}

// RustASTExtractor is a zero-dependency ASTExtractor adapter for Rust source files (.rs).
type RustASTExtractor struct{}

// NewRustASTExtractor constructs the built-in Rust ASTExtractor adapter.
func NewRustASTExtractor() *RustASTExtractor {
	return &RustASTExtractor{}
}

// Language returns the canonical language identifier ("rust").
func (e *RustASTExtractor) Language() string {
	return astLangRust
}

// Extensions returns the Rust file extensions handled by this adapter.
func (e *RustASTExtractor) Extensions() []string {
	out := make([]string, len(rustExtensions))
	copy(out, rustExtensions)
	return out
}

// Extract inspects data for filePath and returns deterministically sorted Rust
// structural declarations. Unsafe paths, empty/binary/oversized inputs, and
// malformed or unbalanced syntax fail closed without panicking.
func (e *RustASTExtractor) Extract(filePath string, data []byte, opts SearchOptions) ([]Match, error) {
	if isUnsafeASTPath(filePath) || len(data) == 0 || isUnsafeASTInput(data) {
		return nil, nil
	}
	lines := bytes.Split(data, []byte("\n"))
	syms := extractRustSymbols(lines)
	return buildPolyglotMatches(filePath, lines, syms, opts)
}

// rustLexerState tracks nested multi-line block comments (`/* ... */`) while
// masking comments, string literals, and char literals with spaces to preserve
// exact byte/column offsets without disturbing Rust lifetimes (`'a`, `'static`).
type rustLexerState struct {
	blockCommentDepth int
}

// sanitizeLine strips single-line comments, nested multi-line block comments,
// quoted string bodies, and character literals while preserving byte offsets.
func (s *rustLexerState) sanitizeLine(raw []byte) string {
	n := len(raw)
	if n == 0 {
		return ""
	}
	out := make([]byte, n)
	for i := 0; i < n; {
		if s.blockCommentDepth > 0 {
			if raw[i] == '/' && i+1 < n && raw[i+1] == '*' {
				out[i] = ' '
				out[i+1] = ' '
				s.blockCommentDepth++
				i += 2
				continue
			}
			if raw[i] == '*' && i+1 < n && raw[i+1] == '/' {
				out[i] = ' '
				out[i+1] = ' '
				s.blockCommentDepth--
				i += 2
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
				s.blockCommentDepth++
				i += 2
				continue
			}
		}

		if ch == '"' {
			out[i] = '"'
			i++
			for i < n {
				if raw[i] == '\\' && i+1 < n {
					out[i] = ' '
					out[i+1] = ' '
					i += 2
					continue
				}
				if raw[i] == '"' {
					out[i] = '"'
					i++
					break
				}
				out[i] = ' '
				i++
			}
			continue
		}

		// Mask character literals ('x', '\'') while leaving Rust lifetimes ('a, 'static) intact.
		if ch == '\'' {
			if i+3 < n && raw[i+1] == '\\' && raw[i+3] == '\'' {
				out[i], out[i+1], out[i+2], out[i+3] = ' ', ' ', ' ', ' '
				i += 4
				continue
			}
			if i+2 < n && raw[i+1] != '\'' && raw[i+2] == '\'' {
				out[i], out[i+1], out[i+2] = ' ', ' ', ' '
				i += 3
				continue
			}
		}

		out[i] = ch
		i++
	}
	return string(out)
}

type rustImplScope struct {
	name  string
	depth int
}

func extractRustSymbols(lines [][]byte) []polyglotSymbol {
	var syms []polyglotSymbol
	var lexer rustLexerState
	var implStack []rustImplScope
	pendingImpl := ""
	braceDepth := 0

	for i, raw := range lines {
		if len(raw) > DefaultMaxASTLineBytes {
			continue
		}
		line := lexer.sanitizeLine(raw)
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}

		lineNo := i + 1
		if m := reRustStruct.FindStringSubmatchIndex(line); m != nil {
			syms = append(syms, polyglotSymbol{Kind: rustSymKindStruct, Name: line[m[2]:m[3]], Line: lineNo, Column: m[2] + 1})
		} else if m := reRustEnum.FindStringSubmatchIndex(line); m != nil {
			syms = append(syms, polyglotSymbol{Kind: rustSymKindEnum, Name: line[m[2]:m[3]], Line: lineNo, Column: m[2] + 1})
		} else if m := reRustTrait.FindStringSubmatchIndex(line); m != nil {
			syms = append(syms, polyglotSymbol{Kind: rustSymKindTrait, Name: line[m[2]:m[3]], Line: lineNo, Column: m[2] + 1})
		} else if m := reRustType.FindStringSubmatchIndex(line); m != nil {
			syms = append(syms, polyglotSymbol{Kind: rustSymKindType, Name: line[m[2]:m[3]], Line: lineNo, Column: m[2] + 1})
		} else if m := reRustImpl.FindStringSubmatchIndex(line); m != nil {
			target := line[m[2]:m[3]]
			if strings.Contains(line, "{") {
				implStack = append(implStack, rustImplScope{name: target, depth: braceDepth + 1})
				pendingImpl = ""
			} else if !strings.HasSuffix(trimmed, ";") {
				pendingImpl = target
			}
		} else if m := reRustFn.FindStringSubmatchIndex(line); m != nil {
			name := line[m[2]:m[3]]
			kind := rustSymKindFunc
			recv := ""
			if len(implStack) > 0 && braceDepth >= implStack[len(implStack)-1].depth {
				kind = rustSymKindMethod
				recv = implStack[len(implStack)-1].name
			}
			syms = append(syms, polyglotSymbol{
				Kind:     kind,
				Name:     name,
				Receiver: recv,
				Line:     lineNo,
				Column:   m[2] + 1,
			})
		}

		if pendingImpl != "" && strings.Contains(line, "{") {
			implStack = append(implStack, rustImplScope{name: pendingImpl, depth: braceDepth + 1})
			pendingImpl = ""
		}

		braceDepth += strings.Count(line, "{") - strings.Count(line, "}")
		if braceDepth < 0 {
			braceDepth = 0
		}
		for len(implStack) > 0 && braceDepth < implStack[len(implStack)-1].depth {
			implStack = implStack[:len(implStack)-1]
		}
	}
	return syms
}
