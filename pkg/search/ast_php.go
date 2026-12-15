package search

import (
	"bytes"
	"regexp"
	"strings"
)

const (
	// astLangPHP is the canonical language identifier for the PHP AST extractor adapter.
	astLangPHP = "php"

	phpExt = ".php"

	phpSymKindClass     = "class"
	phpSymKindInterface = "interface"
	phpSymKindEnum      = "enum"
	phpSymKindFunc      = "func"
	phpSymKindMethod    = "method"

	phpRawKindTrait    = "trait"
	phpOpenTagPrefix   = "<?"
	phpCloseTag        = "?>"
	phpAttributePrefix = "#["
)

var (
	// PHP structural declaration matchers (precompiled at package init).
	rePHPType = regexp.MustCompile(`^\s*(?:(?:abstract|final|readonly)\s+)*(class|interface|trait|enum)\s+([A-Za-z_][A-Za-z0-9_]*)`)
	rePHPFunc = regexp.MustCompile(`^\s*(?:(?:public|protected|private|static|final|abstract)\s+)*function\s+&?\s*([A-Za-z_][A-Za-z0-9_]*)\s*\(`)
)

// PHPASTExtractor is a zero-dependency ASTExtractor adapter for PHP (.php).
type PHPASTExtractor struct{}

// NewPHPASTExtractor constructs the built-in PHP ASTExtractor adapter.
func NewPHPASTExtractor() *PHPASTExtractor {
	return &PHPASTExtractor{}
}

// Language returns the canonical language identifier ("php").
func (e *PHPASTExtractor) Language() string {
	return astLangPHP
}

// Extensions returns the PHP file extensions handled by this adapter.
func (e *PHPASTExtractor) Extensions() []string {
	return []string{phpExt}
}

// Extract inspects data for filePath and returns deterministically sorted PHP
// structural declarations. Unsafe paths, empty/binary/oversized inputs, and
// malformed or unbalanced syntax fail closed without panicking.
func (e *PHPASTExtractor) Extract(filePath string, data []byte, opts SearchOptions) ([]Match, error) {
	if isUnsafeASTPath(filePath) || len(data) == 0 || isUnsafeASTInput(data) {
		return nil, nil
	}
	lines := bytes.Split(data, []byte("\n"))
	syms := extractPHPSymbols(lines)
	return buildPolyglotMatches(filePath, lines, syms, opts)
}

// phpLexerState tracks multi-line block comments (/* ... */) and heredoc/nowdoc
// bodies (<<<EOT / <<<'EOT' / <<<"EOT") while masking comments and quoted string
// interiors with spaces to preserve exact byte/column offsets.
type phpLexerState struct {
	inBlockComment bool
	inHeredoc      bool
	heredocDelim   string
}

func isPHPIdentStart(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || b == '_'
}

func isPHPIdentPart(b byte) bool {
	return isPHPIdentStart(b) || (b >= '0' && b <= '9')
}

// matchPHPHeredocStart checks whether raw[pos:] starts a PHP heredoc or nowdoc
// opener such as <<<EOT, <<<'EOT', <<<"EOT", or <<< EOT.
func matchPHPHeredocStart(raw []byte, pos int) (delim string, nextPos int, ok bool) {
	n := len(raw)
	if pos+3 >= n || raw[pos] != '<' || raw[pos+1] != '<' || raw[pos+2] != '<' {
		return "", 0, false
	}
	j := pos + 3
	for j < n && (raw[j] == ' ' || raw[j] == '\t') {
		j++
	}
	if j >= n {
		return "", 0, false
	}
	var quote byte
	if raw[j] == '\'' || raw[j] == '"' {
		quote = raw[j]
		j++
	}
	if j >= n || !isPHPIdentStart(raw[j]) {
		return "", 0, false
	}
	start := j
	for j < n && isPHPIdentPart(raw[j]) {
		j++
	}
	delim = string(raw[start:j])
	if quote != 0 {
		if j >= n || raw[j] != quote {
			return "", 0, false
		}
		j++
	}
	return delim, j, true
}

// matchPHPHeredocEnd reports whether trimmed closes an active PHP heredoc/nowdoc.
// Supports PHP 7.3+ flexible heredoc closing markers (e.g. "EOT", "EOT;", "EOT,").
func matchPHPHeredocEnd(trimmed, delim string) bool {
	if !strings.HasPrefix(trimmed, delim) {
		return false
	}
	if len(trimmed) == len(delim) {
		return true
	}
	return !isPHPIdentPart(trimmed[len(delim)])
}

func (s *phpLexerState) scanBlockComment(raw, out []byte, i int) int {
	if raw[i] == '*' && i+1 < len(raw) && raw[i+1] == '/' {
		out[i] = ' '
		out[i+1] = ' '
		s.inBlockComment = false
		return i + 2
	}
	out[i] = ' '
	return i + 1
}

// sanitizeLine strips // comments, # comments (preserving PHP 8 #[...] attributes),
// multi-line /* ... */ block comments, single/double quoted string interiors, and
// heredoc/nowdoc bodies while preserving exact byte offsets.
func (s *phpLexerState) sanitizeLine(raw []byte) string {
	if s.inHeredoc {
		trimmed := strings.TrimSpace(string(bytes.TrimSuffix(raw, []byte("\r"))))
		if matchPHPHeredocEnd(trimmed, s.heredocDelim) {
			s.inHeredoc = false
			s.heredocDelim = ""
		}
		return ""
	}

	var pendingDelim string
	sanitized := sanitizeASTLine(raw, func(raw, out []byte, i int) (int, bool) {
		return s.stepLine(raw, out, i, &pendingDelim)
	})
	if pendingDelim != "" {
		s.inHeredoc = true
		s.heredocDelim = pendingDelim
	}
	return sanitized
}

func (s *phpLexerState) stepLine(raw, out []byte, i int, pendingDelim *string) (int, bool) {
	if s.inBlockComment {
		return s.scanBlockComment(raw, out, i), false
	}

	n := len(raw)
	ch := raw[i]
	if ch == '/' && i+1 < n {
		switch raw[i+1] {
		case '/':
			maskASTLineTail(out, i)
			return n, true
		case '*':
			out[i], out[i+1] = ' ', ' '
			s.inBlockComment = true
			return i + 2, false
		}
	}

	if ch == '#' && (i+1 >= n || raw[i+1] != '[') {
		maskASTLineTail(out, i)
		return n, true
	}

	if ch == '"' || ch == '\'' {
		return consumeCStyleQuotedLiteral(raw, out, i), false
	}

	if ch == '<' && i+2 < n && raw[i+1] == '<' && raw[i+2] == '<' && *pendingDelim == "" {
		if delim, nextPos, ok := matchPHPHeredocStart(raw, i); ok {
			*pendingDelim = delim
			copy(out[i:nextPos], raw[i:nextPos])
			return nextPos, false
		}
	}

	out[i] = ch
	return i + 1, false
}

type phpScopeFrame struct {
	name  string
	depth int
}

type phpSymbolParser struct {
	syms        []polyglotSymbol
	lexer       phpLexerState
	classStack  []phpScopeFrame
	braceDepth  int
	pendingType string
}

func (p *phpSymbolParser) currentReceiver() string {
	if len(p.classStack) == 0 {
		return ""
	}
	top := p.classStack[len(p.classStack)-1]
	if p.braceDepth == top.depth {
		return top.name
	}
	return ""
}

func (p *phpSymbolParser) advanceBraces(line string) {
	openCount := strings.Count(line, "{")
	closeCount := strings.Count(line, "}")
	if p.pendingType != "" && openCount > 0 {
		if openCount > closeCount {
			p.classStack = append(p.classStack, phpScopeFrame{name: p.pendingType, depth: p.braceDepth + 1})
		}
		p.pendingType = ""
	}
	p.braceDepth += openCount - closeCount
	if p.braceDepth < 0 {
		p.braceDepth = 0
	}
	for len(p.classStack) > 0 && p.braceDepth < p.classStack[len(p.classStack)-1].depth {
		p.classStack = p.classStack[:len(p.classStack)-1]
	}
}

func extractPHPSymbols(lines [][]byte) []polyglotSymbol {
	var p phpSymbolParser

	for i, raw := range lines {
		if len(raw) > DefaultMaxASTLineBytes {
			continue
		}
		line := p.lexer.sanitizeLine(raw)
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, phpOpenTagPrefix) || trimmed == phpCloseTag || strings.HasPrefix(trimmed, phpAttributePrefix) {
			continue
		}

		lineNo := i + 1
		if m := rePHPType.FindStringSubmatchIndex(line); m != nil {
			kind := line[m[2]:m[3]]
			if kind == phpRawKindTrait {
				kind = phpSymKindInterface
			}
			name := line[m[4]:m[5]]
			p.syms = append(p.syms, polyglotSymbol{
				Kind:   kind,
				Name:   name,
				Line:   lineNo,
				Column: m[4] + 1,
			})
			if strings.Contains(line, "{") {
				if strings.Count(line, "{") > strings.Count(line, "}") {
					p.classStack = append(p.classStack, phpScopeFrame{name: name, depth: p.braceDepth + 1})
				}
				p.pendingType = ""
			} else if !strings.HasSuffix(trimmed, ";") {
				p.pendingType = name
			}
		} else if m := rePHPFunc.FindStringSubmatchIndex(line); m != nil {
			name := line[m[2]:m[3]]
			recv := p.currentReceiver()
			kind := phpSymKindFunc
			if recv != "" {
				kind = phpSymKindMethod
			}
			p.syms = append(p.syms, polyglotSymbol{
				Kind:     kind,
				Name:     name,
				Receiver: recv,
				Line:     lineNo,
				Column:   m[2] + 1,
			})
		}

		p.advanceBraces(line)
	}
	return p.syms
}
