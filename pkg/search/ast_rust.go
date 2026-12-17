package search

import (
	"bytes"
	"regexp"
	"strings"
	"unicode/utf8"
)

const (
	rustSymKindStruct = "struct"
	rustSymKindEnum   = "enum"
	rustSymKindTrait  = "trait"
	rustSymKindType   = "type"
	rustSymKindModule = "module"
	rustSymKindFunc   = "func"
	rustSymKindMethod = "method"

	rustMaxUnicodeEscapeDigits = 8
)

var rustExtensions = []string{".rs"}

var (
	// Rust structural declaration matchers (precompiled at package init).
	reRustStruct = regexp.MustCompile(`^\s*(?:pub(?:\([^)]*\))?\s+)?struct\s+([A-Za-z_][A-Za-z0-9_]*)`)
	reRustEnum   = regexp.MustCompile(`^\s*(?:pub(?:\([^)]*\))?\s+)?enum\s+([A-Za-z_][A-Za-z0-9_]*)`)
	reRustTrait  = regexp.MustCompile(`^\s*(?:pub(?:\([^)]*\))?\s+)?(?:unsafe\s+)?trait\s+([A-Za-z_][A-Za-z0-9_]*)`)
	reRustType   = regexp.MustCompile(`^\s*(?:pub(?:\([^)]*\))?\s+)?type\s+([A-Za-z_][A-Za-z0-9_]*)`)
	reRustMod    = regexp.MustCompile(`^\s*(?:pub(?:\([^)]*\))?\s+)?mod\s+([A-Za-z_][A-Za-z0-9_]*)`)
	reRustImpl   = regexp.MustCompile(`^\s*(?:unsafe\s+)?impl(?:<[^>]*>)?\s+(?:[A-Za-z_][A-Za-z0-9_:<>']*(?:,\s*[A-Za-z0-9_:<>']+)*\s+for\s+)?([A-Za-z_][A-Za-z0-9_]*)`)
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

// rustLexerState tracks nested multi-line block comments (`/* ... */`) and
// multi-line raw string literals (`r"..."`, `r#"..."#`, `br#"..."#`, `cr#"..."#`)
// while masking comments, strings, and char/byte literals with spaces to preserve
// exact byte/column offsets without disturbing Rust lifetimes (`'a`, `'static`).
type rustLexerState struct {
	blockCommentDepth int
	inRawString       bool
	rawStringHashes   int
}

// NewRustLineSanitizer returns a stateful LineSanitizer for Rust source files.
func NewRustLineSanitizer() LineSanitizer {
	return &rustLexerState{}
}

// SanitizeLine strips comments, quoted/raw string bodies, and char/byte literals
// from raw while preserving exact byte offsets and Rust lifetimes (`'a`, `'static`).
func (s *rustLexerState) SanitizeLine(raw []byte) string {
	return s.sanitizeLine(raw)
}

// sanitizeLine strips single-line comments, nested multi-line block comments,
// quoted/raw string bodies, and character/byte literals while preserving byte offsets.
func (s *rustLexerState) sanitizeLine(raw []byte) string {
	return sanitizeASTLine(raw, s.stepLine)
}

func (s *rustLexerState) scanRawString(raw, out []byte, i int) int {
	if raw[i] == '"' && hasNHashes(raw, i+1, s.rawStringHashes) {
		out[i] = '"'
		for h := 1; h <= s.rawStringHashes; h++ {
			out[i+h] = ' '
		}
		end := i + 1 + s.rawStringHashes
		s.inRawString = false
		s.rawStringHashes = 0
		return end
	}
	out[i] = ' '
	return i + 1
}

func (s *rustLexerState) stepLine(raw, out []byte, i int) (int, bool) {
	n := len(raw)
	if s.blockCommentDepth > 0 {
		if raw[i] == '/' && i+1 < n && raw[i+1] == '*' {
			out[i], out[i+1] = ' ', ' '
			s.blockCommentDepth++
			return i + 2, false
		}
		if raw[i] == '*' && i+1 < n && raw[i+1] == '/' {
			out[i], out[i+1] = ' ', ' '
			s.blockCommentDepth--
			return i + 2, false
		}
		out[i] = ' '
		return i + 1, false
	}

	if s.inRawString {
		return s.scanRawString(raw, out, i), false
	}

	ch := raw[i]
	if ch == '/' && i+1 < n {
		switch raw[i+1] {
		case '/':
			maskASTLineTail(out, i)
			return n, true
		case '*':
			out[i], out[i+1] = ' ', ' '
			s.blockCommentDepth++
			return i + 2, false
		}
	}

	if quoteIdx, hashes, ok := matchRustRawStringStart(raw, i); ok {
		maskRustRange(out, i, quoteIdx)
		out[quoteIdx] = '"'
		s.inRawString = true
		s.rawStringHashes = hashes
		return quoteIdx + 1, false
	}

	if (ch == 'b' || ch == 'c') && i+1 < n && raw[i+1] == '"' && (i == 0 || !isRustIdentByte(raw[i-1])) {
		out[i] = ' '
		return consumeCStyleQuotedLiteral(raw, out, i+1), false
	}

	if ch == '"' {
		return consumeCStyleQuotedLiteral(raw, out, i), false
	}

	if ch == 'b' && i+1 < n && raw[i+1] == '\'' && (i == 0 || !isRustIdentByte(raw[i-1])) {
		if end, ok := matchRustCharLiteralEnd(raw, i+1); ok {
			maskRustRange(out, i, end)
			return end, false
		}
	}

	// Mask character literals ('x', '\'', '\x7f', '\u{1F600}') while leaving Rust lifetimes ('a, 'static) intact.
	if ch == '\'' {
		if end, ok := matchRustCharLiteralEnd(raw, i); ok {
			maskRustRange(out, i, end)
			return end, false
		}
	}

	out[i] = ch
	return i + 1, false
}

func maskRustRange(out []byte, start, end int) {
	for j := start; j < end; j++ {
		out[j] = ' '
	}
}

func isRustIdentByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_'
}

func isRustHexByte(b byte) bool {
	return (b >= '0' && b <= '9') || (b >= 'a' && b <= 'f') || (b >= 'A' && b <= 'F')
}

func hasNHashes(raw []byte, start, count int) bool {
	if start+count > len(raw) {
		return false
	}
	for k := 0; k < count; k++ {
		if raw[start+k] != '#' {
			return false
		}
	}
	return true
}

func matchRustRawStringStart(raw []byte, i int) (int, int, bool) {
	if i > 0 && isRustIdentByte(raw[i-1]) {
		return 0, 0, false
	}
	pos := i
	switch {
	case raw[i] == 'r':
		pos++
	case (raw[i] == 'b' || raw[i] == 'c') && i+1 < len(raw) && raw[i+1] == 'r':
		pos += 2
	default:
		return 0, 0, false
	}
	hashes := 0
	for pos+hashes < len(raw) && raw[pos+hashes] == '#' {
		hashes++
	}
	quoteIdx := pos + hashes
	if quoteIdx >= len(raw) || raw[quoteIdx] != '"' {
		return 0, 0, false
	}
	return quoteIdx, hashes, true
}

func matchRustCharLiteralEnd(raw []byte, quoteIdx int) (int, bool) {
	n := len(raw)
	if quoteIdx+1 >= n {
		return 0, false
	}
	next := raw[quoteIdx+1]
	if next == '\\' {
		if quoteIdx+2 >= n {
			return 0, false
		}
		esc := raw[quoteIdx+2]
		if esc == 'u' && quoteIdx+3 < n && raw[quoteIdx+3] == '{' {
			j := quoteIdx + 4
			limit := j + rustMaxUnicodeEscapeDigits + 4
			if limit > n {
				limit = n
			}
			digits := 0
			for j < limit && raw[j] != '}' {
				if isRustHexByte(raw[j]) {
					digits++
				} else if raw[j] != '_' {
					return 0, false
				}
				j++
			}
			if digits > 0 && j < n && raw[j] == '}' && j+1 < n && raw[j+1] == '\'' {
				return j + 2, true
			}
			return 0, false
		}
		if esc == 'x' && quoteIdx+5 < n && isRustHexByte(raw[quoteIdx+3]) && isRustHexByte(raw[quoteIdx+4]) && raw[quoteIdx+5] == '\'' {
			return quoteIdx + 6, true
		}
		if quoteIdx+3 < n && raw[quoteIdx+3] == '\'' {
			return quoteIdx + 4, true
		}
		return 0, false
	}
	if next == '\'' {
		return 0, false
	}
	if quoteIdx+2 < n && raw[quoteIdx+2] == '\'' {
		return quoteIdx + 3, true
	}
	r, size := utf8.DecodeRune(raw[quoteIdx+1:])
	if r != utf8.RuneError && size > 1 && quoteIdx+1+size < n && raw[quoteIdx+1+size] == '\'' {
		return quoteIdx + 1 + size + 1, true
	}
	return 0, false
}

type rustImplScope struct {
	name  string
	depth int
}

var rustSimpleDeclMatchers = []struct {
	re   *regexp.Regexp
	kind string
}{
	{re: reRustStruct, kind: rustSymKindStruct},
	{re: reRustEnum, kind: rustSymKindEnum},
	{re: reRustTrait, kind: rustSymKindTrait},
	{re: reRustType, kind: rustSymKindType},
	{re: reRustMod, kind: rustSymKindModule},
}

func matchRustSimpleDecl(line string, lineNo int) (polyglotSymbol, bool) {
	for _, matcher := range rustSimpleDeclMatchers {
		if m := matcher.re.FindStringSubmatchIndex(line); m != nil {
			return polyglotSymbol{Kind: matcher.kind, Name: line[m[2]:m[3]], Line: lineNo, Column: m[2] + 1}, true
		}
	}
	return polyglotSymbol{}, false
}

func extractRustLineSymbol(line, trimmed string, lineNo, braceDepth int, implStack []rustImplScope, pendingImpl string) ([]polyglotSymbol, []rustImplScope, string) {
	if sym, ok := matchRustSimpleDecl(line, lineNo); ok {
		return []polyglotSymbol{sym}, implStack, pendingImpl
	}
	if m := reRustImpl.FindStringSubmatchIndex(line); m != nil {
		target := line[m[2]:m[3]]
		if strings.Contains(line, "{") {
			return nil, append(implStack, rustImplScope{name: target, depth: braceDepth + 1}), ""
		}
		if !strings.HasSuffix(trimmed, ";") {
			return nil, implStack, target
		}
		return nil, implStack, pendingImpl
	}
	if m := reRustFn.FindStringSubmatchIndex(line); m != nil {
		kind := rustSymKindFunc
		recv := ""
		if len(implStack) > 0 && braceDepth >= implStack[len(implStack)-1].depth {
			kind = rustSymKindMethod
			recv = implStack[len(implStack)-1].name
		}
		return []polyglotSymbol{{
			Kind:     kind,
			Name:     line[m[2]:m[3]],
			Receiver: recv,
			Line:     lineNo,
			Column:   m[2] + 1,
		}}, implStack, pendingImpl
	}
	return nil, implStack, pendingImpl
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

		var lineSyms []polyglotSymbol
		lineSyms, implStack, pendingImpl = extractRustLineSymbol(line, trimmed, i+1, braceDepth, implStack, pendingImpl)
		syms = append(syms, lineSyms...)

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
