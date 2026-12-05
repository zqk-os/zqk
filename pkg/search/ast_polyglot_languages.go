package search

import (
	"regexp"
	"strings"
)

var (
	// React wrapped component & multi-line arrow declarations
	reTSReactWrapper = regexp.MustCompile(`^\s*(?:export\s+(?:default\s+)?)?const\s+([A-Za-z_$][A-Za-z0-9_$]*)(?:\s*:\s*[^=]+)?\s*=\s*(?:React\.)?(?:memo|forwardRef|lazy)\s*(?:<[^>]*>)?\s*\(`)
	reTSMultiArrowFn = regexp.MustCompile(`^\s*(?:export\s+)?const\s+([A-Za-z_$][A-Za-z0-9_$]*)(?:\s*:\s*[^=]+)?\s*=\s*(?:async\s+)?\(`)

	// C / C++ declarations
	reCppClassStruct  = regexp.MustCompile(`^\s*(?:typedef\s+)?(?:class|struct|union)\s+(?:alignas\([^)]*\)\s+)?(?:[A-Z0-9_]+_API\s+)?([A-Za-z_][A-Za-z0-9_]*)\b`)
	reCppEnum         = regexp.MustCompile(`^\s*(?:typedef\s+)?enum\s+(?:class\s+|struct\s+)?([A-Za-z_][A-Za-z0-9_]*)\b`)
	reCppTypedefAlias = regexp.MustCompile(`^\s*\}\s*([A-Za-z_][A-Za-z0-9_]*)\s*;`)
	reCppOutOfLine    = regexp.MustCompile(`^\s*(?:[\w:*&<>~\[\]\s]+?\s+)?([A-Za-z_][A-Za-z0-9_]*)(?:<[^>]*>)?::(~?[A-Za-z_][A-Za-z0-9_]*)\s*\(`)
	reCppFunc         = regexp.MustCompile(`^\s*(?:(?:static|inline|extern|virtual|constexpr|consteval|explicit|friend|unsigned|signed|const|volatile|struct|enum)\s+)*(?:[A-Za-z_][A-Za-z0-9_:<>]*[\s*&]+)+([A-Za-z_][A-Za-z0-9_]*)\s*\([^;]*$`)
	reCppMethodInCls  = regexp.MustCompile(`^\s*(?:(?:virtual|static|inline|constexpr|explicit|friend|override|final|const|unsigned|signed)\s+)*(?:[A-Za-z_][A-Za-z0-9_:<>]*[\s*&]+)?(~?[A-Za-z_][A-Za-z0-9_]*)\s*\(`)

	// Java declarations
	reJavaType   = regexp.MustCompile(`^\s*(?:(?:public|protected|private|abstract|final|static|sealed|non-sealed|strictfp)\s+)*(?:(@interface|interface|class|record|enum))\s+([A-Za-z_][A-Za-z0-9_]*)`)
	reJavaMethod = regexp.MustCompile(`^\s*(?:(?:public|protected|private|static|final|abstract|synchronized|native|default|strictfp)\s+)*(?:<[^>]+>\s+)?(?:[A-Za-z_][A-Za-z0-9_<>\[\].,?\s]*\s+)?([A-Za-z_][A-Za-z0-9_]*)\s*\(`)

	// Vue.js SFC script block tags & Options API component name
	reVueScriptOpen  = regexp.MustCompile(`(?i)^\s*<script\b[^>]*>`)
	reVueScriptClose = regexp.MustCompile(`(?i)</script\s*>`)
	reVueCompName    = regexp.MustCompile(`^\s*name\s*:\s*['"]([A-Za-z_][A-Za-z0-9_-]*)['"]`)

	// Shell (bash / sh / zsh) function declarations
	reShellFuncKeyword = regexp.MustCompile(`^\s*function\s+([A-Za-z_][A-Za-z0-9_:-]*)(?:\s*\(\s*\))?\s*(?:\{|$)`)
	reShellFuncPOSIX   = regexp.MustCompile(`^\s*([A-Za-z_][A-Za-z0-9_:-]*)\s*\(\s*\)\s*(?:\{|$)`)

	// Ruby declarations
	reRubyModule = regexp.MustCompile(`^(\s*)module\s+([A-Z][A-Za-z0-9_:]*)`)
	reRubyClass  = regexp.MustCompile(`^(\s*)class\s+([A-Z][A-Za-z0-9_:]*)`)
	reRubyDef    = regexp.MustCompile(`^(\s*)def\s+(?:self\.)?([A-Za-z_][A-Za-z0-9_]*[!?=]?)`)

	// Kotlin declarations
	reKotlinType  = regexp.MustCompile(`^\s*(?:(?:public|private|protected|internal|abstract|final|open|sealed|data|inner|value|inline|annotation|companion|expect|actual|external|fun)\s+)*(enum\s+class|class|interface|object)\s+([A-Za-z_][A-Za-z0-9_]*)`)
	reKotlinAlias = regexp.MustCompile(`^\s*(?:(?:public|private|protected|internal)\s+)*typealias\s+([A-Za-z_][A-Za-z0-9_]*)`)
	reKotlinFun   = regexp.MustCompile(`^\s*(?:(?:public|private|protected|internal|override|open|final|abstract|suspend|inline|infix|operator|tailrec|external|expect|actual)\s+)*fun\s+(?:<[^>]+>\s+)?(?:([A-Za-z_][A-Za-z0-9_<>?]*)\.)?([A-Za-z_][A-Za-z0-9_]*)\s*\(`)

	// Swift declarations
	reSwiftType  = regexp.MustCompile(`^\s*(?:(?:public|private|fileprivate|internal|open|final|indirect|nonisolated|distributed)\s+)*(class|struct|enum|protocol|actor|extension)\s+([A-Za-z_][A-Za-z0-9_]*)`)
	reSwiftAlias = regexp.MustCompile(`^\s*(?:(?:public|private|fileprivate|internal|open)\s+)*typealias\s+([A-Za-z_][A-Za-z0-9_]*)`)
	reSwiftFunc  = regexp.MustCompile(`^\s*(?:(?:public|private|fileprivate|internal|open|static|class|override|mutating|nonmutating|final|nonisolated|async)\s+)*func\s+([A-Za-z_][A-Za-z0-9_]*)\s*(?:<[^>]+>)?\s*\(`)
)

var cCppControlKeywords = map[string]bool{
	"if": true, "for": true, "while": true, "switch": true, "catch": true,
	"return": true, "sizeof": true, "alignof": true, "decltype": true,
	"else": true, "do": true, "delete": true, "new": true, "throw": true,
	"static_assert": true, "namespace": true, "using": true, "typedef": true,
}

var javaControlKeywords = map[string]bool{
	"if": true, "for": true, "while": true, "switch": true, "catch": true,
	"return": true, "else": true, "try": true, "finally": true, "do": true,
	"synchronized": true, "throw": true, "new": true, "super": true, "this": true,
	"assert": true, "class": true, "interface": true, "enum": true, "record": true,
}

func extractCCppSymbols(lines [][]byte) []polyglotSymbol {
	var syms []polyglotSymbol
	type scopeFrame struct {
		name  string
		depth int
	}
	var classStack []scopeFrame
	var nsDepths []int
	braceDepth := 0
	inBlockComment := false
	pendingTypedefBlock := false

	for i, raw := range lines {
		line := string(raw)
		trimmed := strings.TrimSpace(line)
		if inBlockComment {
			if strings.Contains(trimmed, "*/") {
				inBlockComment = false
			}
			continue
		}
		if trimmed == "" || strings.HasPrefix(trimmed, "//") || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if strings.HasPrefix(trimmed, "/*") {
			if !strings.Contains(trimmed, "*/") {
				inBlockComment = true
			}
			continue
		}

		lineNo := i + 1
		if strings.HasPrefix(trimmed, "typedef struct") || strings.HasPrefix(trimmed, "typedef union") || strings.HasPrefix(trimmed, "typedef enum") {
			if !strings.HasSuffix(trimmed, ";") {
				pendingTypedefBlock = true
			}
		}

		if pendingTypedefBlock {
			if m := reCppTypedefAlias.FindStringSubmatchIndex(line); m != nil {
				syms = append(syms, polyglotSymbol{Kind: "struct", Name: line[m[2]:m[3]], Line: lineNo, Column: m[2] + 1})
				pendingTypedefBlock = false
			}
		}

		matchedDecl := false
		if strings.HasPrefix(trimmed, "namespace ") && strings.Contains(trimmed, "{") && !strings.Contains(trimmed, "}") {
			nsDepths = append(nsDepths, braceDepth+1)
			matchedDecl = true
		} else if m := reCppEnum.FindStringSubmatchIndex(line); m != nil && !strings.HasSuffix(trimmed, ";") {
			syms = append(syms, polyglotSymbol{Kind: "enum", Name: line[m[2]:m[3]], Line: lineNo, Column: m[2] + 1})
			matchedDecl = true
		} else if m := reCppClassStruct.FindStringSubmatchIndex(line); m != nil && !strings.HasSuffix(trimmed, ";") {
			name := line[m[2]:m[3]]
			kind := "struct"
			if strings.Contains(trimmed, "class ") {
				kind = "class"
			} else if strings.Contains(trimmed, "union ") {
				kind = "union"
			}
			syms = append(syms, polyglotSymbol{Kind: kind, Name: name, Line: lineNo, Column: m[2] + 1})
			classStack = append(classStack, scopeFrame{name: name, depth: braceDepth + 1})
			matchedDecl = true
		} else if m := reCppOutOfLine.FindStringSubmatchIndex(line); m != nil {
			recv := line[m[2]:m[3]]
			name := line[m[4]:m[5]]
			if !cCppControlKeywords[name] {
				syms = append(syms, polyglotSymbol{Kind: "method", Name: name, Receiver: recv, Line: lineNo, Column: m[4] + 1})
				matchedDecl = true
			}
		}

		if !matchedDecl && len(classStack) > 0 && braceDepth == classStack[len(classStack)-1].depth {
			if !strings.HasSuffix(trimmed, ":") && !strings.HasPrefix(trimmed, "using ") && !strings.HasPrefix(trimmed, "typedef ") {
				if m := reCppMethodInCls.FindStringSubmatchIndex(line); m != nil {
					name := line[m[2]:m[3]]
					if !cCppControlKeywords[name] {
						syms = append(syms, polyglotSymbol{
							Kind:     "method",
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
			if m := reCppFunc.FindStringSubmatchIndex(line); m != nil {
				name := line[m[2]:m[3]]
				if !cCppControlKeywords[name] {
					syms = append(syms, polyglotSymbol{Kind: "func", Name: name, Line: lineNo, Column: m[2] + 1})
				}
			}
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

func extractJavaSymbols(lines [][]byte) []polyglotSymbol {
	var syms []polyglotSymbol
	type typeFrame struct {
		name  string
		depth int
	}
	var stack []typeFrame
	braceDepth := 0
	inBlockComment := false

	for i, raw := range lines {
		line := string(raw)
		trimmed := strings.TrimSpace(line)
		if inBlockComment {
			if strings.Contains(trimmed, "*/") {
				inBlockComment = false
			}
			continue
		}
		if trimmed == "" || strings.HasPrefix(trimmed, "//") || strings.HasPrefix(trimmed, "*") || strings.HasPrefix(trimmed, "package ") || strings.HasPrefix(trimmed, "import ") {
			continue
		}
		if strings.HasPrefix(trimmed, "/*") {
			if !strings.Contains(trimmed, "*/") {
				inBlockComment = true
			}
			continue
		}
		if strings.HasPrefix(trimmed, "@") && !strings.HasPrefix(trimmed, "@interface ") {
			continue
		}

		lineNo := i + 1
		if m := reJavaType.FindStringSubmatchIndex(line); m != nil {
			rawKind := line[m[2]:m[3]]
			name := line[m[4]:m[5]]
			kind := rawKind
			if rawKind == "@interface" {
				kind = "interface"
			}
			syms = append(syms, polyglotSymbol{Kind: kind, Name: name, Line: lineNo, Column: m[4] + 1})
			stack = append(stack, typeFrame{name: name, depth: braceDepth + 1})
		} else if len(stack) > 0 && braceDepth == stack[len(stack)-1].depth {
			if strings.Contains(line, "(") && !strings.Contains(trimmed, "=") {
				if m := reJavaMethod.FindStringSubmatchIndex(line); m != nil {
					name := line[m[2]:m[3]]
					if !javaControlKeywords[name] {
						syms = append(syms, polyglotSymbol{
							Kind:     "method",
							Name:     name,
							Receiver: stack[len(stack)-1].name,
							Line:     lineNo,
							Column:   m[2] + 1,
						})
					}
				}
			}
		}

		braceDepth += strings.Count(line, "{") - strings.Count(line, "}")
		if braceDepth < 0 {
			braceDepth = 0
		}
		for len(stack) > 0 && braceDepth < stack[len(stack)-1].depth {
			stack = stack[:len(stack)-1]
		}
	}
	return syms
}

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

func extractRubySymbols(lines [][]byte) []polyglotSymbol {
	var syms []polyglotSymbol
	type rubyScope struct {
		name   string
		indent int
	}
	var scopeStack []rubyScope
	inBlockComment := false

	for i, raw := range lines {
		line := string(raw)
		trimmed := strings.TrimSpace(line)
		if inBlockComment {
			if strings.HasPrefix(trimmed, "=end") {
				inBlockComment = false
			}
			continue
		}
		if strings.HasPrefix(trimmed, "=begin") {
			inBlockComment = true
			continue
		}
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}

		indent := len(line) - len(strings.TrimLeft(line, " \t"))
		if trimmed == "end" || strings.HasPrefix(trimmed, "end ") || strings.HasPrefix(trimmed, "end#") {
			for len(scopeStack) > 0 && indent <= scopeStack[len(scopeStack)-1].indent {
				scopeStack = scopeStack[:len(scopeStack)-1]
			}
			continue
		}
		for len(scopeStack) > 0 && indent <= scopeStack[len(scopeStack)-1].indent {
			scopeStack = scopeStack[:len(scopeStack)-1]
		}

		lineNo := i + 1
		if m := reRubyModule.FindStringSubmatchIndex(line); m != nil {
			name := line[m[4]:m[5]]
			syms = append(syms, polyglotSymbol{
				Kind:   "module",
				Name:   name,
				Line:   lineNo,
				Column: m[4] + 1,
			})
			scopeStack = append(scopeStack, rubyScope{name: name, indent: indent})
		} else if m := reRubyClass.FindStringSubmatchIndex(line); m != nil {
			name := line[m[4]:m[5]]
			syms = append(syms, polyglotSymbol{
				Kind:   "class",
				Name:   name,
				Line:   lineNo,
				Column: m[4] + 1,
			})
			scopeStack = append(scopeStack, rubyScope{name: name, indent: indent})
		} else if m := reRubyDef.FindStringSubmatchIndex(line); m != nil {
			name := line[m[4]:m[5]]
			kind := "func"
			recv := ""
			if len(scopeStack) > 0 && indent > scopeStack[len(scopeStack)-1].indent {
				kind = "method"
				recv = scopeStack[len(scopeStack)-1].name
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

func extractKotlinSymbols(lines [][]byte) []polyglotSymbol {
	var syms []polyglotSymbol
	type ktScope struct {
		name  string
		depth int
	}
	var stack []ktScope
	braceDepth := 0
	inBlockComment := false

	for i, raw := range lines {
		line := string(raw)
		trimmed := strings.TrimSpace(line)
		if inBlockComment {
			if strings.Contains(trimmed, "*/") {
				inBlockComment = false
			}
			continue
		}
		if trimmed == "" || strings.HasPrefix(trimmed, "//") {
			continue
		}
		if strings.HasPrefix(trimmed, "/*") {
			if !strings.Contains(trimmed, "*/") {
				inBlockComment = true
			}
			continue
		}

		lineNo := i + 1
		if m := reKotlinType.FindStringSubmatchIndex(line); m != nil {
			rawKind := strings.TrimSpace(line[m[2]:m[3]])
			name := line[m[4]:m[5]]
			kind := rawKind
			if strings.HasPrefix(rawKind, "enum") {
				kind = "enum"
			} else if rawKind == "object" {
				kind = "class"
			}
			syms = append(syms, polyglotSymbol{
				Kind:   kind,
				Name:   name,
				Line:   lineNo,
				Column: m[4] + 1,
			})
			if strings.Contains(line, "{") {
				stack = append(stack, ktScope{name: name, depth: braceDepth + 1})
			}
		} else if m := reKotlinAlias.FindStringSubmatchIndex(line); m != nil {
			syms = append(syms, polyglotSymbol{
				Kind:   "type",
				Name:   line[m[2]:m[3]],
				Line:   lineNo,
				Column: m[2] + 1,
			})
		} else if m := reKotlinFun.FindStringSubmatchIndex(line); m != nil {
			extRecv := ""
			if m[2] >= 0 && m[3] >= 0 {
				extRecv = strings.TrimRight(strings.Split(line[m[2]:m[3]], "<")[0], "?")
			}
			name := line[m[4]:m[5]]
			kind := "func"
			recv := extRecv
			if recv != "" {
				kind = "method"
			} else if len(stack) > 0 && braceDepth >= stack[len(stack)-1].depth {
				kind = "method"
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

		braceDepth += strings.Count(line, "{") - strings.Count(line, "}")
		if braceDepth < 0 {
			braceDepth = 0
		}
		for len(stack) > 0 && braceDepth < stack[len(stack)-1].depth {
			stack = stack[:len(stack)-1]
		}
	}
	return syms
}

func extractSwiftSymbols(lines [][]byte) []polyglotSymbol {
	var syms []polyglotSymbol
	type swiftScope struct {
		name  string
		depth int
	}
	var stack []swiftScope
	braceDepth := 0
	inBlockComment := false

	for i, raw := range lines {
		line := string(raw)
		trimmed := strings.TrimSpace(line)
		if inBlockComment {
			if strings.Contains(trimmed, "*/") {
				inBlockComment = false
			}
			continue
		}
		if trimmed == "" || strings.HasPrefix(trimmed, "//") {
			continue
		}
		if strings.HasPrefix(trimmed, "/*") {
			if !strings.Contains(trimmed, "*/") {
				inBlockComment = true
			}
			continue
		}

		lineNo := i + 1
		if m := reSwiftType.FindStringSubmatchIndex(line); m != nil {
			rawKind := line[m[2]:m[3]]
			name := line[m[4]:m[5]]
			if rawKind != "extension" {
				kind := rawKind
				switch rawKind {
				case "protocol":
					kind = "interface"
				case "actor":
					kind = "class"
				}
				syms = append(syms, polyglotSymbol{
					Kind:   kind,
					Name:   name,
					Line:   lineNo,
					Column: m[4] + 1,
				})
			}
			if strings.Contains(line, "{") {
				stack = append(stack, swiftScope{name: name, depth: braceDepth + 1})
			}
		} else if m := reSwiftAlias.FindStringSubmatchIndex(line); m != nil {
			syms = append(syms, polyglotSymbol{
				Kind:   "type",
				Name:   line[m[2]:m[3]],
				Line:   lineNo,
				Column: m[2] + 1,
			})
		} else if m := reSwiftFunc.FindStringSubmatchIndex(line); m != nil {
			name := line[m[2]:m[3]]
			kind := "func"
			recv := ""
			if len(stack) > 0 && braceDepth >= stack[len(stack)-1].depth {
				kind = "method"
				recv = stack[len(stack)-1].name
			}
			syms = append(syms, polyglotSymbol{
				Kind:     kind,
				Name:     name,
				Receiver: recv,
				Line:     lineNo,
				Column:   m[2] + 1,
			})
		}

		braceDepth += strings.Count(line, "{") - strings.Count(line, "}")
		if braceDepth < 0 {
			braceDepth = 0
		}
		for len(stack) > 0 && braceDepth < stack[len(stack)-1].depth {
			stack = stack[:len(stack)-1]
		}
	}
	return syms
}
