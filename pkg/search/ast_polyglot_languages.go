package search

import "regexp"

var (
	// React wrapped component & multi-line arrow declarations
	reTSReactWrapper = regexp.MustCompile(`^\s*(?:export\s+(?:default\s+)?)?const\s+([A-Za-z_$][A-Za-z0-9_$]*)(?:\s*:\s*[^=]+)?\s*=\s*(?:React\.)?(?:memo|forwardRef|lazy)\s*(?:<[^>]*>)?\s*\(`)
	reTSMultiArrowFn = regexp.MustCompile(`^\s*(?:export\s+)?const\s+([A-Za-z_$][A-Za-z0-9_$]*)(?:\s*:\s*[^=]+)?\s*=\s*(?:async\s+)?\(`)

	// Vue.js SFC script block tags & Options API component name
	reVueScriptOpen  = regexp.MustCompile(`(?i)^\s*<script\b[^>]*>`)
	reVueScriptClose = regexp.MustCompile(`(?i)</script\s*>`)
	reVueCompName    = regexp.MustCompile(`^\s*name\s*:\s*['"]([A-Za-z_][A-Za-z0-9_-]*)['"]`)
)

func extractVueSymbols(lines [][]byte) []polyglotSymbol {
	var syms []polyglotSymbol
	inScript := false
	scriptStartLine := 0
	var scriptLines [][]byte

	flushScript := func() {
		if len(scriptLines) == 0 {
			return
		}
		extracted := extractTypeScriptJSSymbols(scriptLines)
		for _, s := range extracted {
			s.Line += scriptStartLine
			syms = append(syms, s)
		}
		// Also extract Vue Options API component `name: 'MyComponent'`
		for idx, raw := range scriptLines {
			line := string(raw)
			if m := reVueCompName.FindStringSubmatchIndex(line); m != nil {
				syms = append(syms, polyglotSymbol{
					Kind:   "class",
					Name:   line[m[2]:m[3]],
					Line:   scriptStartLine + idx + 1,
					Column: m[2] + 1,
				})
			}
		}
		scriptLines = nil
	}

	for i, raw := range lines {
		line := string(raw)
		if !inScript {
			if reVueScriptOpen.MatchString(line) {
				inScript = true
				scriptStartLine = i + 1
				scriptLines = nil
			}
			continue
		}
		if reVueScriptClose.MatchString(line) {
			flushScript()
			inScript = false
			continue
		}
		scriptLines = append(scriptLines, raw)
	}
	if inScript {
		flushScript()
	}
	return syms
}

// maskASTLineTail replaces out[from:] with spaces to strip trailing single-line
// comments while preserving exact byte/column offsets.
func maskASTLineTail(out []byte, from int) {
	for j := from; j < len(out); j++ {
		out[j] = ' '
	}
}

// consumeCStyleQuotedLiteral masks the interior of a single- or double-quoted
// string/char literal starting at raw[i], handling backslash escapes while
// preserving opening/closing quote delimiters and exact byte/column offsets.
func consumeCStyleQuotedLiteral(raw, out []byte, i int) int {
	n := len(raw)
	quote := raw[i]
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
			return i + 1
		}
		out[i] = ' '
		i++
	}
	return i
}

// scanCStyleBlockComment consumes one step inside a non-nested /* ... */ block
// comment, masking bytes with spaces and clearing *inBlockComment upon */.
func scanCStyleBlockComment(raw, out []byte, i int, inBlockComment *bool) int {
	if raw[i] == '*' && i+1 < len(raw) && raw[i+1] == '/' {
		out[i], out[i+1] = ' ', ' '
		*inBlockComment = false
		return i + 2
	}
	out[i] = ' '
	return i + 1
}

// tryConsumeCStyleComment checks for C-style // line comments and /* block
// comment openers at raw[i], masking comment bytes with spaces while preserving
// exact byte/column offsets.
func tryConsumeCStyleComment(raw, out []byte, i int, inBlockComment *bool) (next int, stop bool, matched bool) {
	n := len(raw)
	if raw[i] != '/' || i+1 >= n {
		return 0, false, false
	}
	switch raw[i+1] {
	case '/':
		maskASTLineTail(out, i)
		return n, true, true
	case '*':
		out[i], out[i+1] = ' ', ' '
		*inBlockComment = true
		return i + 2, false, true
	default:
		return 0, false, false
	}
}

// tryConsumeHashComment masks a # single-line comment starting at raw[i]
// through the end of the line while preserving exact byte/column offsets.
func tryConsumeHashComment(raw, out []byte, i int) (next int, stop bool, matched bool) {
	if raw[i] != '#' {
		return 0, false, false
	}
	maskASTLineTail(out, i)
	return len(raw), true, true
}

// stepQuotedOrCopy consumes a single- or double-quoted literal at raw[i], or
// copies raw[i] verbatim to out[i] and advances by one byte.
func stepQuotedOrCopy(raw, out []byte, i int) (int, bool) {
	ch := raw[i]
	if ch == '"' || ch == '\'' {
		return consumeCStyleQuotedLiteral(raw, out, i), false
	}
	out[i] = ch
	return i + 1, false
}

// sanitizeASTLine allocates an offset-preserving output buffer for raw and
// invokes step(raw, out, i) across the line until all bytes are consumed or
// step signals stop (e.g., after masking a trailing single-line comment).
func sanitizeASTLine(raw []byte, step func(raw, out []byte, i int) (next int, stop bool)) string {
	if len(raw) == 0 {
		return ""
	}
	out := make([]byte, len(raw))
	for i := 0; i < len(raw); {
		next, stop := step(raw, out, i)
		if stop {
			break
		}
		if next <= i {
			i++
		} else {
			i = next
		}
	}
	return string(out)
}
