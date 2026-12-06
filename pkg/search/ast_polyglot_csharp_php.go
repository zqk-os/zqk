package search

import (
	"regexp"
	"strings"
)

var (
	// C# declarations
	reCSharpType   = regexp.MustCompile(`^\s*(?:(?:public|private|protected|internal|abstract|sealed|static|partial|readonly|ref|file|unsafe|new)\s+)*(record\s+struct|record\s+class|class|struct|interface|record|enum)\s+([A-Za-z_][A-Za-z0-9_]*)`)
	reCSharpMethod = regexp.MustCompile(`^\s*(?:(?:public|private|protected|internal|static|virtual|override|abstract|sealed|async|extern|unsafe|new|partial)\s+)+(?:[A-Za-z_][A-Za-z0-9_<>,?\[\].\s]*\s+)?([A-Za-z_][A-Za-z0-9_]*)\s*(?:<[^>]+>)?\s*\(`)

	// PHP declarations
	rePHPType = regexp.MustCompile(`^\s*(?:(?:abstract|final|readonly)\s+)*(class|interface|trait|enum)\s+([A-Za-z_][A-Za-z0-9_]*)`)
	rePHPFunc = regexp.MustCompile(`^\s*(?:(?:public|protected|private|static|final|abstract)\s+)*function\s+&?\s*([A-Za-z_][A-Za-z0-9_]*)\s*\(`)
)

var csharpControlKeywords = map[string]bool{
	"if": true, "for": true, "foreach": true, "while": true, "switch": true,
	"catch": true, "lock": true, "using": true, "fixed": true, "return": true,
	"throw": true, "new": true, "nameof": true, "typeof": true, "sizeof": true,
	"when": true, "else": true, "try": true, "finally": true, "do": true,
}

type braceScopeFrame struct {
	name  string
	depth int
}

type braceScopeTracker struct {
	stack          []braceScopeFrame
	depth          int
	pendingName    string
	inBlockComment bool
}

func (t *braceScopeTracker) skipCommentOrBlank(trimmed string, allowHashComment bool) bool {
	if t.inBlockComment {
		if strings.Contains(trimmed, "*/") {
			t.inBlockComment = false
		}
		return true
	}
	if trimmed == "" || strings.HasPrefix(trimmed, "//") {
		return true
	}
	if allowHashComment && strings.HasPrefix(trimmed, "#") && !strings.HasPrefix(trimmed, "#[") {
		return true
	}
	if strings.HasPrefix(trimmed, "/*") {
		if !strings.Contains(trimmed, "*/") {
			t.inBlockComment = true
		}
		return true
	}
	return false
}

func (t *braceScopeTracker) pushTypeScope(name, line string) {
	if strings.Contains(line, "{") {
		t.stack = append(t.stack, braceScopeFrame{name: name, depth: t.depth + 1})
		t.pendingName = ""
		return
	}
	if !strings.HasSuffix(strings.TrimSpace(line), ";") {
		t.pendingName = name
	}
}

func (t *braceScopeTracker) currentReceiver() string {
	if len(t.stack) == 0 {
		return ""
	}
	top := t.stack[len(t.stack)-1]
	if t.depth >= top.depth {
		return top.name
	}
	return ""
}

func (t *braceScopeTracker) advanceBraces(line string) {
	if t.pendingName != "" && strings.Contains(line, "{") {
		t.stack = append(t.stack, braceScopeFrame{name: t.pendingName, depth: t.depth + 1})
		t.pendingName = ""
	}
	t.depth += strings.Count(line, "{") - strings.Count(line, "}")
	if t.depth < 0 {
		t.depth = 0
	}
	for len(t.stack) > 0 && t.depth < t.stack[len(t.stack)-1].depth {
		t.stack = t.stack[:len(t.stack)-1]
	}
}

func normalizeCSharpKind(rawKind string) string {
	fields := strings.Fields(rawKind)
	if len(fields) == 2 && fields[0] == "record" {
		if fields[1] == "struct" {
			return "struct"
		}
		return "class"
	}
	if rawKind == "record" {
		return "class"
	}
	return rawKind
}

func extractCSharpSymbols(lines [][]byte) []polyglotSymbol {
	var syms []polyglotSymbol
	var tracker braceScopeTracker

	for i, raw := range lines {
		line := string(raw)
		trimmed := strings.TrimSpace(line)
		if tracker.skipCommentOrBlank(trimmed, false) || strings.HasPrefix(trimmed, "[") {
			continue
		}

		lineNo := i + 1
		if m := reCSharpType.FindStringSubmatchIndex(line); m != nil {
			rawKind := line[m[2]:m[3]]
			name := line[m[4]:m[5]]
			syms = append(syms, polyglotSymbol{
				Kind:   normalizeCSharpKind(rawKind),
				Name:   name,
				Line:   lineNo,
				Column: m[4] + 1,
			})
			tracker.pushTypeScope(name, line)
		} else if recv := tracker.currentReceiver(); recv != "" {
			if m := reCSharpMethod.FindStringSubmatchIndex(line); m != nil {
				name := line[m[2]:m[3]]
				if !csharpControlKeywords[name] {
					syms = append(syms, polyglotSymbol{
						Kind:     "method",
						Name:     name,
						Receiver: recv,
						Line:     lineNo,
						Column:   m[2] + 1,
					})
				}
			}
		}

		tracker.advanceBraces(line)
	}
	return syms
}

func extractPHPSymbols(lines [][]byte) []polyglotSymbol {
	var syms []polyglotSymbol
	var tracker braceScopeTracker

	for i, raw := range lines {
		line := string(raw)
		trimmed := strings.TrimSpace(line)
		if tracker.skipCommentOrBlank(trimmed, true) || strings.HasPrefix(trimmed, "<?") || trimmed == "?>" {
			continue
		}

		lineNo := i + 1
		if m := rePHPType.FindStringSubmatchIndex(line); m != nil {
			kind := line[m[2]:m[3]]
			if kind == "trait" {
				kind = "interface"
			}
			name := line[m[4]:m[5]]
			syms = append(syms, polyglotSymbol{
				Kind:   kind,
				Name:   name,
				Line:   lineNo,
				Column: m[4] + 1,
			})
			tracker.pushTypeScope(name, line)
		} else if m := rePHPFunc.FindStringSubmatchIndex(line); m != nil {
			name := line[m[2]:m[3]]
			recv := tracker.currentReceiver()
			kind := "func"
			if recv != "" {
				kind = "method"
			}
			syms = append(syms, polyglotSymbol{
				Kind:     kind,
				Name:     name,
				Receiver: recv,
				Line:     lineNo,
				Column:   m[2] + 1,
			})
		}

		tracker.advanceBraces(line)
	}
	return syms
}
