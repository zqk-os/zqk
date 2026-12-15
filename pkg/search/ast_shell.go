package search

import (
	"bytes"
	"regexp"
	"strings"
)

const (
	// astLangShell is the canonical language identifier for the Shell AST extractor adapter.
	astLangShell = "shell"

	shellSymKindFunc = "func"
)

var shellExtensions = []string{".sh", ".bash", ".zsh"}

var (
	// Shell (sh / bash / zsh) function declaration matchers (precompiled at package init).
	reShellFuncKeyword = regexp.MustCompile(`^\s*function\s+([A-Za-z_][A-Za-z0-9_:-]*)(?:\s*\(\s*\))?\s*(?:\{|\s*$)`)
	reShellFuncPOSIX   = regexp.MustCompile(`^\s*([A-Za-z_][A-Za-z0-9_:-]*)\s*\(\s*\)\s*(?:\{|\s*$)`)
)

var shellControlKeywords = map[string]bool{
	"if": true, "then": true, "else": true, "elif": true, "fi": true,
	"for": true, "while": true, "until": true, "do": true, "done": true,
	"case": true, "esac": true, "select": true, "in": true, "time": true,
}

// ShellASTExtractor is a zero-dependency ASTExtractor adapter for POSIX Shell,
// Bash, and Zsh scripts (.sh, .bash, .zsh).
type ShellASTExtractor struct{}

// NewShellASTExtractor constructs the built-in Shell ASTExtractor adapter.
func NewShellASTExtractor() *ShellASTExtractor {
	return &ShellASTExtractor{}
}

// Language returns the canonical language identifier ("shell").
func (e *ShellASTExtractor) Language() string {
	return astLangShell
}

// Extensions returns the Shell file extensions handled by this adapter.
func (e *ShellASTExtractor) Extensions() []string {
	out := make([]string, len(shellExtensions))
	copy(out, shellExtensions)
	return out
}

// Extract inspects data for filePath and returns deterministically sorted Shell
// function declarations. Unsafe paths, empty/binary/oversized inputs, and
// malformed syntax fail closed without panicking.
func (e *ShellASTExtractor) Extract(filePath string, data []byte, opts SearchOptions) ([]Match, error) {
	if isUnsafeASTPath(filePath) || len(data) == 0 || isUnsafeASTInput(data) {
		return nil, nil
	}
	lines := bytes.Split(data, []byte("\n"))
	syms := extractShellSymbols(lines)
	return buildPolyglotMatches(filePath, lines, syms, opts)
}

// shellLexerState tracks active heredoc blocks (<<EOF / <<-EOF / <<'EOF' / <<"EOF")
// while masking # comments and single/double quoted string interiors with spaces
// to preserve exact byte/column offsets.
type shellLexerState struct {
	inHeredoc        bool
	heredocDelim     string
	heredocStripTabs bool
}

func isShellCommentBoundary(b byte) bool {
	switch b {
	case ' ', '\t', ';', '&', '|', '(', ')', '{', '}':
		return true
	default:
		return false
	}
}

func isShellDelimByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_' || b == '-'
}

// matchShellHeredocStart checks whether raw[pos:] starts a shell heredoc opener
// such as <<EOF, <<-EOF, <<'EOF', <<"EOF", <<-'EOF', or <<\EOF while rejecting
// Bash/Zsh here-strings (<<<).
func matchShellHeredocStart(raw []byte, pos int) (delim string, stripTabs bool, nextPos int, ok bool) {
	n := len(raw)
	if pos+2 >= n || raw[pos] != '<' || raw[pos+1] != '<' {
		return "", false, 0, false
	}
	// Reject here-strings (<<<).
	if raw[pos+2] == '<' {
		return "", false, 0, false
	}
	j := pos + 2
	if raw[j] == '-' {
		stripTabs = true
		j++
	}
	for j < n && (raw[j] == ' ' || raw[j] == '\t') {
		j++
	}
	if j >= n {
		return "", false, 0, false
	}
	var quote byte
	if raw[j] == '\'' || raw[j] == '"' {
		quote = raw[j]
		j++
	} else if raw[j] == '\\' {
		j++
	}
	if j >= n || !isShellDelimByte(raw[j]) {
		return "", false, 0, false
	}
	start := j
	for j < n && isShellDelimByte(raw[j]) {
		j++
	}
	delim = string(raw[start:j])
	if quote != 0 {
		if j >= n || raw[j] != quote {
			return "", false, 0, false
		}
		j++
	}
	if j < n && !isShellCommentBoundary(raw[j]) && raw[j] != '\r' && raw[j] != '#' && raw[j] != '>' && raw[j] != '<' {
		return "", false, 0, false
	}
	return delim, stripTabs, j, true
}

// consumeShellSingleQuote masks the interior of a POSIX single-quoted literal
// (where backslashes are literal and do not escape closing quotes).
func consumeShellSingleQuote(raw, out []byte, i int) int {
	n := len(raw)
	out[i] = '\''
	i++
	for i < n {
		if raw[i] == '\'' {
			out[i] = '\''
			return i + 1
		}
		out[i] = ' '
		i++
	}
	return i
}

// sanitizeLine strips # comments, single/double quoted string interiors, and
// heredoc bodies while preserving exact byte offsets.
func (s *shellLexerState) sanitizeLine(raw []byte) string {
	lineNoCR := bytes.TrimSuffix(raw, []byte("\r"))

	if s.inHeredoc {
		candidate := string(lineNoCR)
		if s.heredocStripTabs {
			candidate = strings.TrimLeft(candidate, "\t ")
		}
		if candidate == s.heredocDelim {
			s.inHeredoc = false
			s.heredocDelim = ""
			s.heredocStripTabs = false
		}
		return ""
	}

	n := len(raw)
	if n == 0 {
		return ""
	}

	out := make([]byte, n)
	var pendingDelim string
	var pendingStripTabs bool

	for i := 0; i < n; {
		ch := raw[i]
		if ch == '\\' && i+1 < n {
			out[i] = ' '
			out[i+1] = ' '
			i += 2
			continue
		}

		if ch == '#' && (i == 0 || isShellCommentBoundary(raw[i-1])) {
			for j := i; j < n; j++ {
				out[j] = ' '
			}
			break
		}

		if ch == '\'' {
			i = consumeShellSingleQuote(raw, out, i)
			continue
		}

		if ch == '"' {
			i = consumeCppQuotedLiteral(raw, out, i)
			continue
		}

		if ch == '<' && i+1 < n && raw[i+1] == '<' && pendingDelim == "" {
			if delim, stripTabs, nextPos, ok := matchShellHeredocStart(raw, i); ok {
				pendingDelim = delim
				pendingStripTabs = stripTabs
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
		s.heredocStripTabs = pendingStripTabs
	}

	return string(out)
}

func extractShellSymbols(lines [][]byte) []polyglotSymbol {
	var syms []polyglotSymbol
	var lexer shellLexerState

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
		if m := reShellFuncKeyword.FindStringSubmatchIndex(line); m != nil {
			name := line[m[2]:m[3]]
			if !shellControlKeywords[name] {
				syms = append(syms, polyglotSymbol{
					Kind:   shellSymKindFunc,
					Name:   name,
					Line:   lineNo,
					Column: m[2] + 1,
				})
			}
		} else if m := reShellFuncPOSIX.FindStringSubmatchIndex(line); m != nil {
			name := line[m[2]:m[3]]
			if !shellControlKeywords[name] {
				syms = append(syms, polyglotSymbol{
					Kind:   shellSymKindFunc,
					Name:   name,
					Line:   lineNo,
					Column: m[2] + 1,
				})
			}
		}
	}
	return syms
}
