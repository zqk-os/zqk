package search

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"sort"
	"strings"

	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// CalleeOptions configures a 1-hop outgoing callee lookup for a target symbol.
type CalleeOptions struct {
	// Root is the workspace root directory used for file discovery and relative paths.
	Root string `json:"root,omitempty" yaml:"root,omitempty"`
	// Symbol is the target function or method name (optionally qualified as Receiver.Method or Class::Method).
	Symbol string `json:"symbol" yaml:"symbol"`
	// Paths optionally restricts the search to specific files or subdirectories under Root.
	Paths []string `json:"paths,omitempty" yaml:"paths,omitempty"`
	// Lang optionally restricts the search to a single language (e.g. "go", "c", "cpp", "rust", "java", "python", "typescript", "vue", "react").
	Lang string `json:"lang,omitempty" yaml:"lang,omitempty"`
	// MaxResults caps the number of returned callee entries when > 0.
	MaxResults int `json:"max_results,omitempty" yaml:"max_results,omitempty"`
}

// CalleeDefinition identifies a located definition of the queried caller symbol.
type CalleeDefinition struct {
	File     string `json:"file" yaml:"file"`
	Line     int    `json:"line" yaml:"line"`
	EndLine  int    `json:"end_line,omitempty" yaml:"end_line,omitempty"`
	Kind     string `json:"kind,omitempty" yaml:"kind,omitempty"`
	Receiver string `json:"receiver,omitempty" yaml:"receiver,omitempty"`
	Language string `json:"language,omitempty" yaml:"language,omitempty"`
}

// CalleeEntry represents a single 1-hop outgoing call site inside a definition of the queried symbol.
type CalleeEntry struct {
	CalleeName string `json:"callee_name" yaml:"callee_name"`
	File       string `json:"file" yaml:"file"`
	Line       int    `json:"line" yaml:"line"`
	Column     int    `json:"column" yaml:"column"`
	CallerFile string `json:"caller_file" yaml:"caller_file"`
	CallerLine int    `json:"caller_line" yaml:"caller_line"`
	Language   string `json:"language" yaml:"language"`
	Snippet    string `json:"snippet" yaml:"snippet"`
}

// CalleeResult aggregates the located definitions and 1-hop outgoing callees for a queried symbol.
type CalleeResult struct {
	Symbol          string             `json:"symbol" yaml:"symbol"`
	CallerLocations []CalleeDefinition `json:"caller_locations,omitempty" yaml:"caller_locations,omitempty"`
	Callees         []CalleeEntry      `json:"callees" yaml:"callees"`
	Truncated       bool               `json:"truncated,omitempty" yaml:"truncated,omitempty"`
}

// FindCallees locates definitions of opts.Symbol across supported polyglot source files
// and extracts all 1-hop outgoing function/method calls invoked within those definitions.
func FindCallees(opts CalleeOptions) (*CalleeResult, error) {
	symbol := strings.TrimSpace(opts.Symbol)
	if symbol == "" {
		return nil, fmt.Errorf("symbol name is required for callee lookup")
	}

	root := strings.TrimSpace(opts.Root)
	if root == "" {
		root = "."
	}
	root = filepath.Clean(root)

	exts, err := calleeExtensionsForLang(opts.Lang)
	if err != nil {
		return nil, err
	}

	files, err := calleeCollectFiles(root, opts.Paths, exts)
	if err != nil {
		return nil, err
	}

	targetRecv, targetName := splitCalleeTargetSymbol(symbol)
	if targetName == "" {
		return nil, fmt.Errorf("symbol name is required for callee lookup")
	}

	callerLocs, callees := collectUniqueCallees(root, files, targetRecv, targetName)
	result := &CalleeResult{
		Symbol:          symbol,
		CallerLocations: callerLocs,
		Callees:         callees,
	}
	sortCalleeResult(result)

	if opts.MaxResults > 0 && len(result.Callees) > opts.MaxResults {
		result.Callees = result.Callees[:opts.MaxResults]
		result.Truncated = true
	}

	return result, nil
}

func collectUniqueCallees(root string, files []string, targetRecv, targetName string) ([]CalleeDefinition, []CalleeEntry) {
	type calleeDedupKey struct {
		file       string
		line       int
		calleeName string
	}
	seen := make(map[calleeDedupKey]bool)
	var callerLocs []CalleeDefinition
	callees := []CalleeEntry{}

	for _, absPath := range files {
		data, readErr := fileutil.ReadFile(absPath)
		if readErr != nil || len(data) == 0 || IsBinary(data) {
			continue
		}
		if !containsWholeWordToken(data, targetName, false) {
			continue
		}

		relPath, relErr := filepath.Rel(root, absPath)
		if relErr != nil || strings.HasPrefix(relPath, "..") {
			relPath = absPath
		}
		relPath = filepath.ToSlash(relPath)

		ext := strings.ToLower(filepath.Ext(absPath))
		var defs []CalleeDefinition
		var entries []CalleeEntry

		if ext == ".go" {
			defs, entries = extractGoCallees(relPath, data, targetRecv, targetName)
		} else if isPolyglotASTExt(ext) {
			defs, entries = extractPolyglotCallees(absPath, relPath, ext, data, targetRecv, targetName)
		}

		if len(defs) > 0 {
			callerLocs = append(callerLocs, defs...)
		}
		for _, entry := range entries {
			key := calleeDedupKey{
				file:       entry.File,
				line:       entry.Line,
				calleeName: entry.CalleeName,
			}
			if seen[key] {
				continue
			}
			seen[key] = true
			callees = append(callees, entry)
		}
	}
	return callerLocs, callees
}

func compareCalleeFileAndLine(fileA string, lineA int, fileB string, lineB int) (bool, bool) {
	if fileA != fileB {
		return true, fileA < fileB
	}
	if lineA != lineB {
		return true, lineA < lineB
	}
	return false, false
}

func sortCalleeResult(result *CalleeResult) {
	sort.SliceStable(result.CallerLocations, func(i, j int) bool {
		a, b := result.CallerLocations[i], result.CallerLocations[j]
		if decided, less := compareCalleeFileAndLine(a.File, a.Line, b.File, b.Line); decided {
			return less
		}
		return a.EndLine < b.EndLine
	})

	sort.SliceStable(result.Callees, func(i, j int) bool {
		a, b := result.Callees[i], result.Callees[j]
		if decided, less := compareCalleeFileAndLine(a.File, a.Line, b.File, b.Line); decided {
			return less
		}
		if a.CalleeName != b.CalleeName {
			return a.CalleeName < b.CalleeName
		}
		return a.Column < b.Column
	})
}

func calleeCollectFiles(root string, paths []string, exts []string) ([]string, error) {
	searchOpts := SearchOptions{
		FileExtensions: exts,
	}

	if len(paths) == 0 {
		files, err := CollectFiles(root, searchOpts)
		if err != nil {
			return nil, err
		}
		sort.Strings(files)
		return files, nil
	}

	seen := make(map[string]bool)
	var all []string
	for _, rawPath := range paths {
		p := strings.TrimSpace(rawPath)
		if p == "" {
			continue
		}
		if !filepath.IsAbs(p) {
			p = filepath.Join(root, p)
		}
		collected, err := CollectFiles(p, searchOpts)
		if err != nil {
			return nil, err
		}
		for _, f := range collected {
			clean := filepath.Clean(f)
			if !seen[clean] {
				seen[clean] = true
				all = append(all, clean)
			}
		}
	}
	sort.Strings(all)
	return all, nil
}

func calleeExtensionsForLang(lang string) ([]string, error) {
	norm := strings.ToLower(strings.TrimSpace(lang))
	if norm == "" {
		return SupportedASTExtensions(), nil
	}
	switch norm {
	case "go", "golang":
		return []string{".go"}, nil
	case "c":
		return []string{".c", ".h"}, nil
	case "cpp", "c++", "cxx":
		return []string{".cpp", ".cc", ".cxx", ".hpp", ".hh", ".hxx", ".h"}, nil
	case "rust", "rs":
		return []string{".rs"}, nil
	case "java":
		return []string{".java"}, nil
	case "python", "py":
		return []string{".py"}, nil
	case "typescript", "ts", "javascript", "js":
		return []string{".ts", ".tsx", ".js", ".jsx", ".mjs", ".cjs"}, nil
	case "vue", "vuejs", "vue.js":
		return []string{".vue"}, nil
	case "react", "tsx", "jsx":
		return []string{".tsx", ".jsx"}, nil
	default:
		return nil, fmt.Errorf("unsupported language filter %q", lang)
	}
}

func calleeLanguageForExt(ext string) string {
	switch strings.ToLower(ext) {
	case ".go":
		return "go"
	case ".c", ".h":
		return "c"
	case ".cpp", ".cc", ".cxx", ".hpp", ".hh", ".hxx":
		return "cpp"
	case ".rs":
		return "rust"
	case ".java":
		return "java"
	case ".py":
		return "python"
	case ".ts", ".js", ".mjs", ".cjs":
		return "typescript"
	case ".tsx", ".jsx":
		return "react"
	case ".vue":
		return "vue"
	default:
		return ""
	}
}

func splitCalleeTargetSymbol(symbol string) (receiver, name string) {
	if idx := strings.LastIndex(symbol, "::"); idx >= 0 {
		return strings.TrimSpace(symbol[:idx]), strings.TrimSpace(symbol[idx+2:])
	}
	if idx := strings.LastIndex(symbol, "."); idx >= 0 {
		return strings.TrimSpace(symbol[:idx]), strings.TrimSpace(symbol[idx+1:])
	}
	return "", strings.TrimSpace(symbol)
}

var goPrimitiveTypeConversions = map[string]bool{
	"bool": true, "byte": true, "complex64": true, "complex128": true,
	"error": true, "float32": true, "float64": true,
	"int": true, "int8": true, "int16": true, "int32": true, "int64": true,
	"rune": true, "string": true,
	"uint": true, "uint8": true, "uint16": true, "uint32": true, "uint64": true, "uintptr": true,
}

func extractGoCallees(relPath string, data []byte, targetRecv, targetName string) ([]CalleeDefinition, []CalleeEntry) {
	fset := token.NewFileSet()
	fileNode, err := parser.ParseFile(fset, relPath, data, parser.ParseComments)
	if err != nil {
		return nil, nil
	}

	lines := bytes.Split(data, []byte("\n"))
	numLines := len(lines)

	var defs []CalleeDefinition
	var entries []CalleeEntry

	for _, decl := range fileNode.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Body == nil {
			continue
		}
		if fn.Name.Name != targetName {
			continue
		}
		recv := receiverTypeName(fn.Recv)
		if targetRecv != "" && (recv == "" || !matchASTReceiver(targetRecv, recv, false)) {
			continue
		}

		startPos := fset.Position(fn.Pos())
		endPos := fset.Position(fn.End())
		kind := "func"
		if recv != "" {
			kind = "method"
		}
		defs = append(defs, CalleeDefinition{
			File:     relPath,
			Line:     startPos.Line,
			EndLine:  endPos.Line,
			Kind:     kind,
			Receiver: recv,
			Language: "go",
		})

		ast.Inspect(fn.Body, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			calleeName, pos := resolveGoCallExprName(call.Fun)
			if calleeName == "" || goPrimitiveTypeConversions[calleeName] {
				return true
			}
			callPos := fset.Position(pos)
			snippet := ""
			if callPos.Line >= 1 && callPos.Line <= numLines {
				snippet = strings.TrimSpace(string(lines[callPos.Line-1]))
			}
			entries = append(entries, CalleeEntry{
				CalleeName: calleeName,
				File:       relPath,
				Line:       callPos.Line,
				Column:     callPos.Column,
				CallerFile: relPath,
				CallerLine: startPos.Line,
				Language:   "go",
				Snippet:    snippet,
			})
			return true
		})
	}

	return defs, entries
}

func resolveGoCallExprName(expr ast.Expr) (string, token.Pos) {
	switch fn := expr.(type) {
	case *ast.Ident:
		return fn.Name, fn.Pos()
	case *ast.SelectorExpr:
		return fn.Sel.Name, fn.Sel.Pos()
	case *ast.IndexExpr:
		return resolveGoCallExprName(fn.X)
	case *ast.IndexListExpr:
		return resolveGoCallExprName(fn.X)
	default:
		return "", token.NoPos
	}
}

func extractPolyglotCallees(absPath, relPath, ext string, data []byte, targetRecv, targetName string) ([]CalleeDefinition, []CalleeEntry) {
	allDecls, err := ASTSearchFile(absPath, data, SearchOptions{Mode: ModeAST})
	if err != nil || len(allDecls) == 0 {
		return nil, nil
	}

	lines := bytes.Split(data, []byte("\n"))
	computeDeclEndLines(ext, lines, allDecls)
	maskedLines := calleeMaskLines(ext, lines)
	lang := calleeLanguageForExt(ext)

	var defs []CalleeDefinition
	var entries []CalleeEntry

	for _, decl := range allDecls {
		if decl.SymbolKind != "func" && decl.SymbolKind != "method" {
			continue
		}
		if decl.SymbolName != targetName {
			continue
		}
		if targetRecv != "" && (decl.Receiver == "" || !matchASTReceiver(targetRecv, decl.Receiver, false)) {
			continue
		}

		startLine := decl.Line
		endLine := decl.EndLine
		if endLine < startLine {
			endLine = startLine
		}
		if startLine < 1 || startLine > len(lines) {
			continue
		}
		if endLine > len(lines) {
			endLine = len(lines)
		}

		defs = append(defs, CalleeDefinition{
			File:     relPath,
			Line:     startLine,
			EndLine:  endLine,
			Kind:     decl.SymbolKind,
			Receiver: decl.Receiver,
			Language: lang,
		})

		bodyStartLine, bodyStartCol := findPolyglotBodyStart(ext, maskedLines, startLine-1, endLine-1)
		for lineIdx := bodyStartLine; lineIdx <= endLine-1; lineIdx++ {
			colOffset := 0
			if lineIdx == bodyStartLine {
				colOffset = bodyStartCol
			}
			lineBytes := maskedLines[lineIdx]
			if colOffset >= len(lineBytes) {
				continue
			}
			calls := scanLineCallSites(lineBytes[colOffset:], colOffset)
			snippet := strings.TrimSpace(string(lines[lineIdx]))
			for _, c := range calls {
				entries = append(entries, CalleeEntry{
					CalleeName: c.name,
					File:       relPath,
					Line:       lineIdx + 1,
					Column:     c.col,
					CallerFile: relPath,
					CallerLine: startLine,
					Language:   lang,
					Snippet:    snippet,
				})
			}
		}
	}

	return defs, entries
}

// calleeMaskLines masks comments and string literals across all supported languages,
// extending maskNonCodeLines to also mask JS/TS/React/Vue backtick template literals.
func calleeMaskLines(ext string, lines [][]byte) [][]byte {
	masked := maskNonCodeLines(ext, lines)
	switch ext {
	case ".ts", ".tsx", ".js", ".jsx", ".mjs", ".cjs", ".vue":
		return maskBacktickTemplateLiterals(masked)
	default:
		return masked
	}
}

func maskBacktickTemplateLiterals(lines [][]byte) [][]byte {
	out := make([][]byte, len(lines))
	inTemplate := false
	for idx, raw := range lines {
		buf := make([]byte, len(raw))
		copy(buf, raw)
		n := len(buf)
		for i := 0; i < n; {
			if inTemplate {
				if buf[i] == '\\' && i+1 < n {
					buf[i], buf[i+1] = ' ', ' '
					i += 2
					continue
				}
				if buf[i] == '`' {
					buf[i] = ' '
					inTemplate = false
					i++
					continue
				}
				buf[i] = ' '
				i++
				continue
			}
			if buf[i] == '`' {
				buf[i] = ' '
				inTemplate = true
				i++
				continue
			}
			i++
		}
		out[idx] = buf
	}
	return out
}

// findPolyglotBodyStart returns the 0-based (lineIdx, byteOffset) where the function
// body begins, skipping the function declaration signature so the declaration name
// itself is never reported as a callee.
func findPolyglotBodyStart(ext string, maskedLines [][]byte, startIdx, endIdx int) (int, int) {
	if ext == ".py" {
		parenDepth := 0
		seenParen := false
		for i := startIdx; i <= endIdx; i++ {
			line := maskedLines[i]
			for j := 0; j < len(line); j++ {
				switch line[j] {
				case '(':
					parenDepth++
					seenParen = true
				case ')':
					if parenDepth > 0 {
						parenDepth--
					}
				case ':':
					if seenParen && parenDepth == 0 {
						return i, j + 1
					}
				}
			}
		}
		return startIdx + 1, 0
	}

	// Brace-scoped languages (C, C++, Rust, Java, TypeScript, Vue, React).
	// For single-line arrow functions without braces (e.g. `const f = (x) => g(x)`),
	// start right after `=>`.
	if startIdx == endIdx {
		line := maskedLines[startIdx]
		if braceIdx := bytes.IndexByte(line, '{'); braceIdx >= 0 {
			return startIdx, braceIdx + 1
		}
		if arrowIdx := bytes.Index(line, []byte("=>")); arrowIdx >= 0 {
			return startIdx, arrowIdx + 2
		}
		return startIdx + 1, 0
	}

	for i := startIdx; i <= endIdx; i++ {
		if braceIdx := bytes.IndexByte(maskedLines[i], '{'); braceIdx >= 0 {
			return i, braceIdx + 1
		}
	}
	return startIdx + 1, 0
}

type scannedCallSite struct {
	name string
	col  int // 1-based byte column
}

var calleeFilterKeywords = map[string]bool{
	"if": true, "else": true, "elif": true, "for": true, "while": true, "do": true,
	"switch": true, "case": true, "return": true, "catch": true, "try": true,
	"finally": true, "except": true, "throw": true, "throws": true, "raise": true,
	"sizeof": true, "typeof": true, "alignof": true, "decltype": true, "offsetof": true,
	"instanceof": true, "static_assert": true,
	"await": true, "yield": true, "async": true, "new": true, "delete": true, "del": true,
	"match": true, "loop": true, "where": true,
	"in": true, "not": true, "and": true, "or": true, "is": true, "as": true,
	"fn": true, "def": true, "func": true, "function": true,
	"class": true, "struct": true, "enum": true, "union": true, "trait": true,
	"interface": true, "impl": true, "type": true, "record": true,
	"namespace": true, "package": true, "import": true, "export": true, "from": true,
	"using": true, "typedef": true, "template": true, "typename": true,
	"public": true, "private": true, "protected": true, "static": true,
	"const": true, "constexpr": true, "consteval": true, "virtual": true,
	"override": true, "final": true, "abstract": true, "synchronized": true,
	"volatile": true, "extern": true, "inline": true, "explicit": true,
	"let": true, "var": true, "mut": true, "ref": true, "pub": true,
	"crate": true, "super": true, "self": true, "this": true,
	"assert": true, "pass": true, "with": true, "lambda": true,
	"global": true, "nonlocal": true, "goto": true, "break": true, "continue": true,
	"default": true, "void": true, "null": true, "nil": true, "true": true, "false": true,
}

var calleeDeclIntroKeywords = map[string]bool{
	"function": true, "def": true, "fn": true, "func": true,
	"class": true, "struct": true, "interface": true, "enum": true,
}

// scanLineCallSites extracts identifier call sites (ident(...) or ident<T>(...) or ident::<T>(...))
// from a single masked source line.
func scanLineCallSites(segment []byte, baseOffset int) []scannedCallSite {
	n := len(segment)
	var out []scannedCallSite

	for i := 0; i < n; {
		if !isCalleeIdentStart(segment[i]) {
			i++
			continue
		}
		start := i
		i++
		for i < n && isCalleeIdentPart(segment[i]) {
			i++
		}
		ident := string(segment[start:i])

		// Skip whitespace and optional generic type arguments (<...> or ::<...>)
		j := skipCalleeSpaces(segment, i)
		if j+2 < n && segment[j] == ':' && segment[j+1] == ':' && segment[j+2] == '<' {
			if endGen := skipBalancedAngles(segment, j+2); endGen > 0 {
				j = skipCalleeSpaces(segment, endGen)
			}
		} else if j < n && segment[j] == '<' {
			if endGen := skipBalancedAngles(segment, j); endGen > 0 {
				j = skipCalleeSpaces(segment, endGen)
			}
		}

		if j >= n || segment[j] != '(' {
			continue
		}
		if calleeFilterKeywords[ident] {
			continue
		}
		if isPrecededByDeclKeyword(segment, start) {
			continue
		}

		out = append(out, scannedCallSite{
			name: ident,
			col:  baseOffset + start + 1,
		})
	}

	return out
}

func isCalleeIdentStart(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || b == '_' || b == '$'
}

func isCalleeIdentPart(b byte) bool {
	return isCalleeIdentStart(b) || (b >= '0' && b <= '9')
}

func skipCalleeSpaces(buf []byte, pos int) int {
	for pos < len(buf) && (buf[pos] == ' ' || buf[pos] == '\t') {
		pos++
	}
	return pos
}

func skipBalancedAngles(buf []byte, pos int) int {
	if pos >= len(buf) || buf[pos] != '<' {
		return -1
	}
	depth := 0
	for i := pos; i < len(buf); i++ {
		switch buf[i] {
		case '<':
			depth++
		case '>':
			depth--
			if depth == 0 {
				return i + 1
			}
		case ';', '{', '}':
			return -1
		}
	}
	return -1
}

func isPrecededByDeclKeyword(segment []byte, identStart int) bool {
	k := identStart - 1
	for k >= 0 && (segment[k] == ' ' || segment[k] == '\t' || segment[k] == '*') {
		k--
	}
	if k < 0 || !isCalleeIdentPart(segment[k]) {
		return false
	}
	end := k + 1
	for k >= 0 && isCalleeIdentPart(segment[k]) {
		k--
	}
	return calleeDeclIntroKeywords[string(segment[k+1:end])]
}
