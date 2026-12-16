package search

import (
	"bytes"
	"regexp"
	"strings"
)

const (
	pySymKindClass  = "class"
	pySymKindFunc   = "func"
	pySymKindMethod = "method"
	pyTabWidth      = 4
)

var pythonExtensions = []string{".py", ".pyi"}

var (
	// Python structural declaration matchers (precompiled at package init).
	rePythonClass = regexp.MustCompile(`^([ \t]*)class\s+([A-Za-z_][A-Za-z0-9_]*)\s*(?:\(|:)`)
	rePythonDef   = regexp.MustCompile(`^([ \t]*)(?:async\s+)?def\s+([A-Za-z_][A-Za-z0-9_]*)\s*\(`)
)

func init() {
	DefaultASTRegistry().Register(NewPythonASTExtractor())
}

// PythonASTExtractor is a zero-dependency ASTExtractor adapter for
// Python source and stub files (.py, .pyi).
type PythonASTExtractor struct{}

// NewPythonASTExtractor constructs the built-in Python ASTExtractor adapter.
func NewPythonASTExtractor() *PythonASTExtractor {
	return &PythonASTExtractor{}
}

// Language returns the canonical language identifier ("python").
func (e *PythonASTExtractor) Language() string {
	return astLangPython
}

// Extensions returns the Python file extensions handled by this adapter.
func (e *PythonASTExtractor) Extensions() []string {
	out := make([]string, len(pythonExtensions))
	copy(out, pythonExtensions)
	return out
}

// Extract inspects data for filePath and returns deterministically sorted Python
// structural declarations. Unsafe paths, empty/binary/oversized inputs, and
// malformed syntax fail closed without panicking.
func (e *PythonASTExtractor) Extract(filePath string, data []byte, opts SearchOptions) ([]Match, error) {
	if isUnsafeASTPath(filePath) || len(data) == 0 || isUnsafeASTInput(data) {
		return nil, nil
	}
	lines := bytes.Split(data, []byte("\n"))
	syms := extractPythonSymbols(lines)
	return buildPolyglotMatches(filePath, lines, syms, opts)
}

// pythonLexerState tracks multi-line triple-quoted string literals while
// masking comments and string interiors with spaces to preserve byte/column offsets.
type pythonLexerState struct {
	tripleQuote byte
}

func (s *pythonLexerState) scanTripleQuote(raw, out []byte, i int) int {
	n := len(raw)
	if raw[i] == '\\' && i+1 < n {
		out[i], out[i+1] = ' ', ' '
		return i + 2
	}
	if raw[i] == s.tripleQuote && i+2 < n && raw[i+1] == s.tripleQuote && raw[i+2] == s.tripleQuote {
		out[i], out[i+1], out[i+2] = ' ', ' ', ' '
		s.tripleQuote = 0
		return i + 3
	}
	out[i] = ' '
	return i + 1
}

// NewPythonLineSanitizer returns a stateful LineSanitizer for Python source and stub files.
func NewPythonLineSanitizer() LineSanitizer {
	return &pythonLexerState{}
}

// SanitizeLine strips `#` comments and quoted/triple-quoted string bodies from raw while preserving byte offsets.
func (s *pythonLexerState) SanitizeLine(raw []byte) string {
	return s.sanitizeLine(raw)
}

// sanitizeLine strips `#` comments, quoted string interiors, and triple-quoted
// string bodies while preserving exact byte offsets so regex match indices map
// 1:1 to source columns.
func (s *pythonLexerState) sanitizeLine(raw []byte) string {
	return sanitizeASTLine(raw, s.stepLine)
}

func (s *pythonLexerState) stepLine(raw, out []byte, i int) (int, bool) {
	if s.tripleQuote != 0 {
		return s.scanTripleQuote(raw, out, i), false
	}
	if next, stop, ok := tryConsumeHashComment(raw, out, i); ok {
		return next, stop
	}

	ch := raw[i]
	if (ch == '"' || ch == '\'') && i+2 < len(raw) && raw[i+1] == ch && raw[i+2] == ch {
		out[i], out[i+1], out[i+2] = ' ', ' ', ' '
		s.tripleQuote = ch
		return i + 3, false
	}

	return stepQuotedOrCopy(raw, out, i)
}

type pyClassScope struct {
	name   string
	indent int
}

// pythonIndentWidth computes visual indentation depth, expanding tabs to pyTabWidth spaces.
func pythonIndentWidth(prefix string) int {
	width := 0
	for i := 0; i < len(prefix); i++ {
		if prefix[i] == '\t' {
			width += pyTabWidth
		} else {
			width++
		}
	}
	return width
}

func extractPythonSymbols(lines [][]byte) []polyglotSymbol {
	var syms []polyglotSymbol
	var lexer pythonLexerState
	var stack []pyClassScope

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
		if m := rePythonClass.FindStringSubmatchIndex(line); m != nil {
			indent := pythonIndentWidth(line[m[2]:m[3]])
			name := line[m[4]:m[5]]
			for len(stack) > 0 && stack[len(stack)-1].indent >= indent {
				stack = stack[:len(stack)-1]
			}
			syms = append(syms, polyglotSymbol{
				Kind:   pySymKindClass,
				Name:   name,
				Line:   lineNo,
				Column: m[4] + 1,
			})
			stack = append(stack, pyClassScope{name: name, indent: indent})
			continue
		}

		if m := rePythonDef.FindStringSubmatchIndex(line); m != nil {
			indent := pythonIndentWidth(line[m[2]:m[3]])
			name := line[m[4]:m[5]]
			for len(stack) > 0 && stack[len(stack)-1].indent >= indent {
				stack = stack[:len(stack)-1]
			}
			kind := pySymKindFunc
			recv := ""
			if len(stack) > 0 {
				kind = pySymKindMethod
				recv = stack[len(stack)-1].name
			}
			syms = append(syms, polyglotSymbol{
				Kind:     kind,
				Name:     name,
				Receiver: recv,
				Line:     lineNo,
				Column:   m[4] + 1,
			})
		}
	}
	return syms
}
