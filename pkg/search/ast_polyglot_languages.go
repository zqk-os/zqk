package search

import (
	"regexp"
	"strings"
)

var (
	// React wrapped component & multi-line arrow declarations
	reTSReactWrapper = regexp.MustCompile(`^\s*(?:export\s+(?:default\s+)?)?const\s+([A-Za-z_$][A-Za-z0-9_$]*)(?:\s*:\s*[^=]+)?\s*=\s*(?:React\.)?(?:memo|forwardRef|lazy)\s*(?:<[^>]*>)?\s*\(`)
	reTSMultiArrowFn = regexp.MustCompile(`^\s*(?:export\s+)?const\s+([A-Za-z_$][A-Za-z0-9_$]*)(?:\s*:\s*[^=]+)?\s*=\s*(?:async\s+)?\(`)

	// Vue.js SFC script block tags & Options API component name
	reVueScriptOpen  = regexp.MustCompile(`(?i)^\s*<script\b[^>]*>`)
	reVueScriptClose = regexp.MustCompile(`(?i)</script\s*>`)
	reVueCompName    = regexp.MustCompile(`^\s*name\s*:\s*['"]([A-Za-z_][A-Za-z0-9_-]*)['"]`)

	// Shell (bash / sh / zsh) function declarations
	reShellFuncKeyword = regexp.MustCompile(`^\s*function\s+([A-Za-z_][A-Za-z0-9_:-]*)(?:\s*\(\s*\))?\s*(?:\{|$)`)
	reShellFuncPOSIX   = regexp.MustCompile(`^\s*([A-Za-z_][A-Za-z0-9_:-]*)\s*\(\s*\)\s*(?:\{|$)`)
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

var shellControlKeywords = map[string]bool{
	"if": true, "then": true, "else": true, "elif": true, "fi": true,
	"for": true, "while": true, "until": true, "do": true, "done": true,
	"case": true, "esac": true, "select": true, "in": true, "time": true,
}

func extractShellSymbols(lines [][]byte) []polyglotSymbol {
	var syms []polyglotSymbol
	for i, raw := range lines {
		line := string(raw)
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		lineNo := i + 1
		if m := reShellFuncKeyword.FindStringSubmatchIndex(line); m != nil {
			name := line[m[2]:m[3]]
			if !shellControlKeywords[name] {
				syms = append(syms, polyglotSymbol{
					Kind:   "func",
					Name:   name,
					Line:   lineNo,
					Column: m[2] + 1,
				})
			}
		} else if m := reShellFuncPOSIX.FindStringSubmatchIndex(line); m != nil {
			name := line[m[2]:m[3]]
			if !shellControlKeywords[name] {
				syms = append(syms, polyglotSymbol{
					Kind:   "func",
					Name:   name,
					Line:   lineNo,
					Column: m[2] + 1,
				})
			}
		}
	}
	return syms
}
