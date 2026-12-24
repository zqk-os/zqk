package search

import (
	"bytes"
	"context"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/logging"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	trigramMinQueryLen    = 3
	trigramCacheThreshold = 50
)

// searchRefs executes a cross-file symbol definition and reference lookup across
// all supported polyglot AST languages using trigram candidate narrowing.
func (e *Engine) searchRefs(ctx context.Context, targetRoot string, opts SearchOptions, start time.Time) (*SearchResult, error) {
	symbol := strings.TrimSpace(opts.RefsSymbol)
	if symbol == "" {
		return nil, fmt.Errorf("symbol name required for --refs lookup")
	}

	files, err := CollectFiles(targetRoot, opts)
	if err != nil {
		return nil, err
	}

	if len(files) > 0 && len(symbol) >= trigramMinQueryLen && (opts.UseIndex || len(files) > trigramCacheThreshold) {
		files = e.filterFilesWithTrigramIndex(files, symbol, opts)
	}

	state := newSearchExecutionState(len(files), 64)

	for w := 0; w < state.numWorkers; w++ {
		state.wg.Add(1)
		goroutinelabels.NewGoroutine("search_refs_worker", "parallel polyglot symbol reference lookup").StartSimple(func() {
			defer state.wg.Done()
			for path := range state.fileCh {
				if atomic.LoadInt32(&state.stopped) != 0 {
					continue
				}

				select {
				case <-ctx.Done():
					continue
				default:
				}

				data, err := fileutil.ReadFile(path)
				if err != nil || IsBinary(data) {
					continue
				}

				if !containsWholeWordToken(data, symbol, opts.CaseInsensitive) {
					continue
				}

				relPath, err := filepath.Rel(e.projectRoot, path)
				if err != nil {
					relPath = path
				}

				refMatches, err := RefsSearchFile(path, data, opts)
				if err != nil || len(refMatches) == 0 {
					continue
				}

				if opts.FilesWithMatches || opts.Count {
					state.matchesMu.Lock()
					state.collectFileMatch(relPath, len(refMatches), opts)
					state.matchesMu.Unlock()
					continue
				}

				for i := range refMatches {
					refMatches[i].File = relPath
					if len(refMatches[i].LineContent) > 500 {
						refMatches[i].LineContent = refMatches[i].LineContent[:500] + " ... [truncated]"
					}
				}
				state.matchesMu.Lock()
				state.collectedMatches = append(state.collectedMatches, refMatches...)
				state.matchesMu.Unlock()
			}
		})
	}

	dispatchFilesAndWait(ctx, files, state.fileCh, &state.wg, &state.stopped, "search_refs.wait")
	state.finalize(opts, start, sortRefMatches)
	return state.result, nil
}

// filterFilesWithTrigramIndex narrows candidate files to those containing all trigrams of query.
func (e *Engine) filterFilesWithTrigramIndex(files []string, query string, opts SearchOptions) []string {
	var idx *TrigramIndex
	var idxErr error
	if len(files) > trigramCacheThreshold {
		idx, idxErr = e.LoadOrBuildIndex(opts)
	} else {
		idx, idxErr = BuildIndex(files)
	}
	if idxErr != nil {
		logging.LogSwallowedError(idxErr)
	}
	return narrowFilesByTrigramCandidates(idx, query, files)
}

func narrowFilesByTrigramCandidates(idx *TrigramIndex, query string, files []string) []string {
	if idx == nil {
		return files
	}
	candidates := idx.FilterCandidates(query)
	candidateMap := make(map[string]bool, len(candidates))
	for _, c := range candidates {
		candidateMap[filepath.Clean(c)] = true
		if abs, err := filepath.Abs(c); err == nil {
			candidateMap[abs] = true
		}
	}
	filtered := make([]string, 0, len(candidates))
	for _, f := range files {
		cleanF := filepath.Clean(f)
		absF, absErr := filepath.Abs(f)
		if candidateMap[cleanF] || (absErr == nil && candidateMap[absF]) {
			filtered = append(filtered, f)
		}
	}
	return filtered
}

// RefsSearchFile inspects a single source file and classifies whole-word occurrences
// of opts.RefsSymbol as either AST "definition" matches or code "reference" matches
// (excluding comments and string literals) with enclosing symbol context.
func RefsSearchFile(filePath string, data []byte, opts SearchOptions) ([]Match, error) {
	symbol := strings.TrimSpace(opts.RefsSymbol)
	if symbol == "" {
		return nil, fmt.Errorf("symbol name required for --refs lookup")
	}

	if len(data) == 0 {
		var err error
		data, err = fileutil.ReadFile(filePath)
		if err != nil {
			return nil, err
		}
	}

	if IsBinary(data) || !containsWholeWordToken(data, symbol, opts.CaseInsensitive) {
		return nil, nil
	}

	// Extract all AST declarations in this file (without name filter) so we can both
	// classify definitions and determine enclosing symbols for references.
	allDecls, err := ASTSearchFile(filePath, data, SearchOptions{
		Mode:         ModeAST,
		ContextLines: opts.ContextLines,
	})
	if err != nil {
		allDecls = nil
	}

	lines := bytes.Split(data, []byte("\n"))
	ext := strings.ToLower(filepath.Ext(filePath))
	computeDeclEndLines(ext, lines, allDecls)

	var matches []Match
	defLines := make(map[int]bool)

	for _, decl := range allDecls {
		if !matchRefSymbolName(decl.SymbolName, symbol, opts.CaseInsensitive) {
			continue
		}
		if opts.ASTKind != "" && !matchASTKind(opts.ASTKind, decl.SymbolKind) {
			continue
		}
		if opts.ASTReceiver != "" && (decl.Receiver == "" || !matchASTReceiver(opts.ASTReceiver, decl.Receiver, opts.CaseInsensitive)) {
			continue
		}
		decl.File = filePath
		decl.RefRole = RefRoleDefinition
		matches = append(matches, decl)
		defLines[decl.Line] = true
	}

	maskedLines := maskNonCodeLines(ext, lines)
	for i, masked := range maskedLines {
		lineNo := i + 1
		if defLines[lineNo] {
			continue
		}
		col := findWholeWordToken(masked, symbol, opts.CaseInsensitive)
		if col < 0 {
			continue
		}
		before, after := collectASTContext(lines, i, opts.ContextLines)
		matches = append(matches, Match{
			File:            filePath,
			Line:            lineNo,
			Column:          col + 1,
			EndLine:         lineNo,
			LineContent:     string(lines[i]),
			ContextBefore:   before,
			ContextAfter:    after,
			SymbolName:      symbol,
			RefRole:         RefRoleReference,
			EnclosingSymbol: findEnclosingSymbol(allDecls, lineNo),
		})
	}

	sortRefMatches(matches)
	return matches, nil
}

func matchRefSymbolName(declName, target string, caseInsensitive bool) bool {
	if caseInsensitive {
		return strings.EqualFold(declName, target)
	}
	return declName == target
}

func sortRefMatches(matches []Match) {
	sort.SliceStable(matches, func(i, j int) bool {
		a, b := matches[i], matches[j]
		aDef := a.RefRole == RefRoleDefinition
		bDef := b.RefRole == RefRoleDefinition
		if aDef != bDef {
			return aDef
		}
		return compareMatchLocation(a, b) < 0
	})
}

func containsWholeWordToken(data []byte, symbol string, caseInsensitive bool) bool {
	return findWholeWordToken(data, symbol, caseInsensitive) >= 0
}

// findWholeWordToken returns the 0-based byte index of the first whole-word match
// of symbol in line, or -1 if absent.
func findWholeWordToken(line []byte, symbol string, caseInsensitive bool) int {
	if len(symbol) == 0 || len(line) < len(symbol) {
		return -1
	}

	haystack := line
	needle := []byte(symbol)
	if caseInsensitive {
		haystack = bytes.ToLower(line)
		needle = bytes.ToLower(needle)
	}

	offset := 0
	for offset <= len(haystack)-len(needle) {
		idx := bytes.Index(haystack[offset:], needle)
		if idx < 0 {
			return -1
		}
		pos := offset + idx
		if IsWordBoundary(line, pos, pos+len(needle)) {
			return pos
		}
		offset = pos + 1
	}
	return -1
}

// computeDeclEndLines fills EndLine for polyglot declarations where AST extraction
// only records the opening line. Go AST declarations already carry exact EndLine.
func computeDeclEndLines(ext string, lines [][]byte, decls []Match) {
	if ext == ".go" || len(decls) == 0 {
		return
	}
	if ext == ".py" {
		computePythonDeclEndLines(lines, decls)
		return
	}
	computeBraceDeclEndLines(lines, decls)
}

func computePythonDeclEndLines(lines [][]byte, decls []Match) {
	numLines := len(lines)
	for idx := range decls {
		startIdx := decls[idx].Line - 1
		if startIdx < 0 || startIdx >= numLines {
			continue
		}
		baseIndent := leadingIndentWidth(lines[startIdx])
		endLine := decls[idx].Line
		for i := startIdx + 1; i < numLines; i++ {
			trimmed := bytes.TrimSpace(lines[i])
			if len(trimmed) == 0 || trimmed[0] == '#' {
				continue
			}
			if leadingIndentWidth(lines[i]) <= baseIndent {
				break
			}
			endLine = i + 1
		}
		decls[idx].EndLine = endLine
	}
}

func computeBraceDeclEndLines(lines [][]byte, decls []Match) {
	numLines := len(lines)
	for idx := range decls {
		startIdx := decls[idx].Line - 1
		if startIdx < 0 || startIdx >= numLines {
			continue
		}
		depth := 0
		foundOpen := false
		endLine := decls[idx].Line
		for i := startIdx; i < numLines; i++ {
			for _, b := range lines[i] {
				if b == '{' {
					depth++
					foundOpen = true
				} else if b == '}' && foundOpen {
					depth--
				}
			}
			if foundOpen {
				endLine = i + 1
				if depth <= 0 {
					break
				}
			} else if i-startIdx >= 4 {
				// No opening brace nearby (e.g. prototype or single-line arrow func).
				break
			}
		}
		decls[idx].EndLine = endLine
	}
}

func leadingIndentWidth(line []byte) int {
	width := 0
	for _, b := range line {
		switch b {
		case ' ':
			width++
		case '\t':
			width += 4
		default:
		}
	}
	return width
}

// findEnclosingSymbol returns the narrowest declaration enclosing lineNo, formatted as
// "Receiver.Name" for methods or "Name" for top-level declarations.
func findEnclosingSymbol(decls []Match, lineNo int) string {
	bestSpan := -1
	var best Match
	for _, d := range decls {
		if d.Line >= lineNo || d.EndLine < lineNo {
			continue
		}
		span := d.EndLine - d.Line
		if bestSpan < 0 || span < bestSpan || (span == bestSpan && d.Line > best.Line) {
			bestSpan = span
			best = d
		}
	}
	if bestSpan < 0 {
		return ""
	}
	if best.Receiver != "" {
		return best.Receiver + "." + best.SymbolName
	}
	return best.SymbolName
}

// maskNonCodeLines returns a copy of lines with comments and string literals replaced
// by spaces, preserving exact byte column offsets for whole-word reference scanning.
func maskNonCodeLines(ext string, lines [][]byte) [][]byte {
	if ext == ".py" {
		return maskPythonNonCodeLines(lines)
	}
	return maskCLikeNonCodeLines(ext, lines)
}

func maskPythonNonCodeLines(lines [][]byte) [][]byte {
	out := make([][]byte, len(lines))
	var tripleQuote byte // 0, '"', or '\''

	for idx, raw := range lines {
		buf := make([]byte, len(raw))
		copy(buf, raw)
		n := len(buf)

		for i := 0; i < n; {
			if tripleQuote != 0 {
				if i+2 < n && buf[i] == tripleQuote && buf[i+1] == tripleQuote && buf[i+2] == tripleQuote {
					buf[i], buf[i+1], buf[i+2] = ' ', ' ', ' '
					tripleQuote = 0
					i += 3
					continue
				}
				buf[i] = ' '
				i++
				continue
			}

			ch := buf[i]
			if ch == '#' {
				for j := i; j < n; j++ {
					buf[j] = ' '
				}
				break
			}
			if (ch == '"' || ch == '\'') && i+2 < n && buf[i+1] == ch && buf[i+2] == ch {
				tripleQuote = ch
				buf[i], buf[i+1], buf[i+2] = ' ', ' ', ' '
				i += 3
				continue
			}
			if ch == '"' || ch == '\'' {
				quote := ch
				buf[i] = ' '
				i++
				for i < n {
					if buf[i] == '\\' && i+1 < n {
						buf[i], buf[i+1] = ' ', ' '
						i += 2
						continue
					}
					c := buf[i]
					buf[i] = ' '
					i++
					if c == quote {
						break
					}
				}
				continue
			}
			i++
		}
		out[idx] = buf
	}
	return out
}

type cLikeMaskState struct {
	inBlockComment bool
	inHTMLComment  bool
	inRawBacktick  bool
	isGo           bool
	isRust         bool
	isVue          bool
}

func maskCLikeNonCodeLines(ext string, lines [][]byte) [][]byte {
	out := make([][]byte, len(lines))
	state := cLikeMaskState{
		isGo:   ext == ".go",
		isRust: ext == ".rs",
		isVue:  ext == ".vue",
	}
	for idx, raw := range lines {
		out[idx] = maskCLikeLine(raw, &state)
	}
	return out
}

func maskCLikeLine(raw []byte, state *cLikeMaskState) []byte {
	buf := make([]byte, len(raw))
	copy(buf, raw)
	n := len(buf)

	for i := 0; i < n; {
		if next, handled := advanceCLikeActiveState(buf, i, n, state); handled {
			if next < 0 {
				break
			}
			i = next
			continue
		}
		if next, handled := startCLikeDelimiter(buf, i, n, state); handled {
			if next < 0 {
				break
			}
			i = next
			continue
		}
		i++
	}
	return buf
}

func advanceCLikeActiveState(buf []byte, i, n int, state *cLikeMaskState) (int, bool) {
	if state.inBlockComment {
		if i+1 < n && buf[i] == '*' && buf[i+1] == '/' {
			buf[i], buf[i+1] = ' ', ' '
			state.inBlockComment = false
			return i + 2, true
		}
		buf[i] = ' '
		return i + 1, true
	}
	if state.inHTMLComment {
		if i+2 < n && buf[i] == '-' && buf[i+1] == '-' && buf[i+2] == '>' {
			buf[i], buf[i+1], buf[i+2] = ' ', ' ', ' '
			state.inHTMLComment = false
			return i + 3, true
		}
		buf[i] = ' '
		return i + 1, true
	}
	if state.inRawBacktick {
		c := buf[i]
		buf[i] = ' '
		if c == '`' {
			state.inRawBacktick = false
		}
		return i + 1, true
	}
	return 0, false
}

func startCLikeDelimiter(buf []byte, i, n int, state *cLikeMaskState) (int, bool) {
	ch := buf[i]
	if ch == '/' && i+1 < n && buf[i+1] == '/' {
		for j := i; j < n; j++ {
			buf[j] = ' '
		}
		return -1, true
	}
	if ch == '/' && i+1 < n && buf[i+1] == '*' {
		buf[i], buf[i+1] = ' ', ' '
		state.inBlockComment = true
		return i + 2, true
	}
	if state.isVue && ch == '<' && i+3 < n && buf[i+1] == '!' && buf[i+2] == '-' && buf[i+3] == '-' {
		buf[i], buf[i+1], buf[i+2], buf[i+3] = ' ', ' ', ' ', ' '
		state.inHTMLComment = true
		return i + 4, true
	}
	if state.isGo && ch == '`' {
		buf[i] = ' '
		state.inRawBacktick = true
		return i + 1, true
	}
	if ch == '"' {
		return maskEscapedQuotedSpan(buf, i, n, '"'), true
	}
	if ch == '\'' {
		if state.isRust {
			return maskRustCharOrLifetime(buf, i, n), true
		}
		return maskEscapedQuotedSpan(buf, i, n, '\''), true
	}
	return 0, false
}

func maskEscapedQuotedSpan(buf []byte, i, n int, quote byte) int {
	buf[i] = ' '
	i++
	for i < n {
		if buf[i] == '\\' && i+1 < n {
			buf[i], buf[i+1] = ' ', ' '
			i += 2
			continue
		}
		c := buf[i]
		buf[i] = ' '
		i++
		if c == quote {
			break
		}
	}
	return i
}

func maskRustCharOrLifetime(buf []byte, i, n int) int {
	// Distinguish Rust char literals ('a', '\n') from lifetimes ('a, 'static).
	if i+2 < n && buf[i+1] != '\\' && buf[i+2] == '\'' {
		buf[i], buf[i+1], buf[i+2] = ' ', ' ', ' '
		return i + 3
	}
	if i+3 < n && buf[i+1] == '\\' && buf[i+3] == '\'' {
		buf[i], buf[i+1], buf[i+2], buf[i+3] = ' ', ' ', ' ', ' '
		return i + 4
	}
	return i + 1
}
