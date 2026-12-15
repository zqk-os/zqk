package search

import (
	"bytes"
	"regexp"
	"strings"
)

const (
	// astLangRuby is the canonical language identifier for the Ruby AST extractor adapter.
	astLangRuby = "ruby"

	rubySymKindModule = "module"
	rubySymKindClass  = "class"
	rubySymKindFunc   = "func"
	rubySymKindMethod = "method"
	rubySymKindAttr   = "attr"
	rubySymKindConst  = "const"

	rubyExt = ".rb"
)

var (
	// Ruby structural declaration matchers (precompiled at package init).
	reRubyModule  = regexp.MustCompile(`^(\s*)module\s+([A-Z][A-Za-z0-9_:]*)`)
	reRubyClass   = regexp.MustCompile(`^(\s*)class\s+([A-Z][A-Za-z0-9_:]*)`)
	reRubyDef     = regexp.MustCompile(`^(\s*)def\s+(?:[A-Za-z_][A-Za-z0-9_]*\.)?([A-Za-z_][A-Za-z0-9_]*[!?=]?)`)
	reRubyAttr    = regexp.MustCompile(`^(\s*)attr_(?:reader|writer|accessor)\b(.*)$`)
	reRubyAttrSym = regexp.MustCompile(`:([A-Za-z_][A-Za-z0-9_]*)`)
	reRubyConst   = regexp.MustCompile(`^(\s*)([A-Z][A-Z0-9_]*)\s*=(?:[^=>]|$)`)
)

// RubyASTExtractor is a zero-dependency ASTExtractor adapter for Ruby (.rb).
type RubyASTExtractor struct{}

// NewRubyASTExtractor constructs the built-in Ruby ASTExtractor adapter.
func NewRubyASTExtractor() *RubyASTExtractor {
	return &RubyASTExtractor{}
}

// Language returns the canonical language identifier ("ruby").
func (e *RubyASTExtractor) Language() string {
	return astLangRuby
}

// Extensions returns the Ruby file extensions handled by this adapter.
func (e *RubyASTExtractor) Extensions() []string {
	return []string{rubyExt}
}

// Extract parses data for filePath and returns deterministically sorted matches.
// Binary files (containing NUL bytes), oversized files, and malformed syntax
// fail closed without panicking.
func (e *RubyASTExtractor) Extract(filePath string, data []byte, opts SearchOptions) ([]Match, error) {
	if isUnsafeASTInput(data) {
		return nil, nil
	}
	lines := bytes.Split(data, []byte("\n"))
	syms := extractRubySymbols(lines)
	return buildPolyglotMatches(filePath, lines, syms, opts)
}

// rubyLexerState tracks multi-line =begin..=end comments and heredoc bodies
// while masking comments and quoted string interiors with spaces to preserve
// exact byte/column offsets.
type rubyLexerState struct {
	inBlockComment     bool
	inHeredoc          bool
	heredocDelim       string
	heredocAllowIndent bool
}

func isRubyIdentStart(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || b == '_'
}

func isRubyIdentPart(b byte) bool {
	return isRubyIdentStart(b) || (b >= '0' && b <= '9')
}

// matchRubyHeredocStart checks whether raw[pos:] starts a Ruby heredoc opener
// such as <<EOF, <<-EOF, <<~EOF, <<'EOF', <<"EOF", or <<~'EOF'.
// Returns the delimiter string, whether indented closing is permitted, the
// next byte offset after the opener, and ok.
func matchRubyHeredocStart(raw []byte, pos int) (delim string, allowIndent bool, nextPos int, ok bool) {
	n := len(raw)
	if pos+2 >= n || raw[pos] != '<' || raw[pos+1] != '<' {
		return "", false, 0, false
	}
	// Do not match heredoc if immediately preceded by an identifier or closing bracket (likely append <<).
	if pos > 0 && (isRubyIdentPart(raw[pos-1]) || raw[pos-1] == ')' || raw[pos-1] == ']') {
		return "", false, 0, false
	}
	j := pos + 2
	if raw[j] == '-' || raw[j] == '~' {
		allowIndent = true
		j++
	}
	if j >= n {
		return "", false, 0, false
	}
	var quote byte
	if raw[j] == '\'' || raw[j] == '"' || raw[j] == '`' {
		quote = raw[j]
		j++
	}
	if j >= n || !isRubyIdentStart(raw[j]) {
		return "", false, 0, false
	}
	start := j
	for j < n && isRubyIdentPart(raw[j]) {
		j++
	}
	delim = string(raw[start:j])
	if quote != 0 {
		if j >= n || raw[j] != quote {
			return "", false, 0, false
		}
		j++
	}
	return delim, allowIndent, j, true
}

func isRubyBlockCommentDirective(trimmed, directive string) bool {
	if trimmed == directive {
		return true
	}
	if !strings.HasPrefix(trimmed, directive) {
		return false
	}
	rest := trimmed[len(directive):]
	return len(rest) > 0 && (rest[0] == ' ' || rest[0] == '\t')
}

// sanitizeLine strips # comments, =begin..=end block comments, single/double
// quoted string interiors, and heredoc bodies while preserving exact byte offsets.
func (s *rubyLexerState) sanitizeLine(raw []byte) string {
	lineNoCR := bytes.TrimSuffix(raw, []byte("\r"))
	trimmed := strings.TrimSpace(string(lineNoCR))

	if s.inBlockComment {
		if isRubyBlockCommentDirective(trimmed, "=end") {
			s.inBlockComment = false
		}
		return ""
	}

	if s.inHeredoc {
		matchedEnd := false
		if s.heredocAllowIndent {
			matchedEnd = trimmed == s.heredocDelim
		} else {
			matchedEnd = string(lineNoCR) == s.heredocDelim
		}
		if matchedEnd {
			s.inHeredoc = false
			s.heredocDelim = ""
			s.heredocAllowIndent = false
		}
		return ""
	}

	if isRubyBlockCommentDirective(trimmed, "=begin") {
		s.inBlockComment = true
		return ""
	}

	n := len(raw)
	if n == 0 {
		return ""
	}

	out := make([]byte, n)
	var pendingDelim string
	var pendingAllowIndent bool

	for i := 0; i < n; {
		ch := raw[i]
		if ch == '#' {
			for j := i; j < n; j++ {
				out[j] = ' '
			}
			break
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

		if ch == '<' && i+1 < n && raw[i+1] == '<' && pendingDelim == "" {
			if delim, allowIndent, nextPos, ok := matchRubyHeredocStart(raw, i); ok {
				pendingDelim = delim
				pendingAllowIndent = allowIndent
				for j := i; j < nextPos; j++ {
					out[j] = raw[j]
				}
				i = nextPos
				continue
			}
		}

		out[i] = ch
		i++
	}

	if pendingDelim != "" {
		s.inHeredoc = true
		s.heredocDelim = pendingDelim
		s.heredocAllowIndent = pendingAllowIndent
	}

	return string(out)
}

type rubyScope struct {
	name   string
	indent int
}

type rubyScopeRule struct {
	re   *regexp.Regexp
	kind string
}

var rubyScopeRules = []rubyScopeRule{
	{re: reRubyModule, kind: rubySymKindModule},
	{re: reRubyClass, kind: rubySymKindClass},
}

func rubyEnclosingReceiver(scopeStack []rubyScope, indent int) string {
	if len(scopeStack) > 0 && indent > scopeStack[len(scopeStack)-1].indent {
		return scopeStack[len(scopeStack)-1].name
	}
	return ""
}

func matchRubyLine(line string, lineNo, indent int, scopeStack []rubyScope) ([]polyglotSymbol, *rubyScope) {
	for _, rule := range rubyScopeRules {
		if m := rule.re.FindStringSubmatchIndex(line); m != nil {
			name := line[m[4]:m[5]]
			sym := polyglotSymbol{
				Kind:   rule.kind,
				Name:   name,
				Line:   lineNo,
				Column: m[4] + 1,
			}
			return []polyglotSymbol{sym}, &rubyScope{name: name, indent: indent}
		}
	}

	recv := rubyEnclosingReceiver(scopeStack, indent)
	if m := reRubyDef.FindStringSubmatchIndex(line); m != nil {
		kind := rubySymKindFunc
		if recv != "" {
			kind = rubySymKindMethod
		}
		return []polyglotSymbol{{
			Kind:     kind,
			Name:     line[m[4]:m[5]],
			Receiver: recv,
			Line:     lineNo,
			Column:   m[4] + 1,
		}}, nil
	}
	if m := reRubyAttr.FindStringSubmatchIndex(line); m != nil {
		restOffset := m[4]
		rest := line[m[4]:m[5]]
		matches := reRubyAttrSym.FindAllStringSubmatchIndex(rest, -1)
		out := make([]polyglotSymbol, 0, len(matches))
		for _, sm := range matches {
			out = append(out, polyglotSymbol{
				Kind:     rubySymKindAttr,
				Name:     rest[sm[2]:sm[3]],
				Receiver: recv,
				Line:     lineNo,
				Column:   restOffset + sm[2] + 1,
			})
		}
		return out, nil
	}
	if m := reRubyConst.FindStringSubmatchIndex(line); m != nil {
		return []polyglotSymbol{{
			Kind:     rubySymKindConst,
			Name:     line[m[4]:m[5]],
			Receiver: recv,
			Line:     lineNo,
			Column:   m[4] + 1,
		}}, nil
	}
	return nil, nil
}

func extractRubySymbols(lines [][]byte) []polyglotSymbol {
	var syms []polyglotSymbol
	var lexer rubyLexerState
	var scopeStack []rubyScope

	for i, raw := range lines {
		line := lexer.sanitizeLine(raw)
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}

		indent := len(line) - len(strings.TrimLeft(line, " \t"))
		for len(scopeStack) > 0 && indent <= scopeStack[len(scopeStack)-1].indent {
			scopeStack = scopeStack[:len(scopeStack)-1]
		}
		if trimmed == "end" || strings.HasPrefix(trimmed, "end ") || strings.HasPrefix(trimmed, "end\t") || strings.HasPrefix(trimmed, "end;") {
			continue
		}

		matched, pushScope := matchRubyLine(line, i+1, indent, scopeStack)
		if len(matched) > 0 {
			syms = append(syms, matched...)
		}
		if pushScope != nil {
			scopeStack = append(scopeStack, *pushScope)
		}
	}
	return syms
}
