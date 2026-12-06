package search

import (
	"bytes"
	"context"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// CallerMatch represents a single 1-hop caller site where an enclosing
// function, method, or constructor invokes or references a target symbol.
type CallerMatch struct {
	File       string `json:"file" yaml:"file"`
	CallerName string `json:"caller_name" yaml:"caller_name"`
	CallerKind string `json:"caller_kind" yaml:"caller_kind"`
	CallerLine int    `json:"caller_line" yaml:"caller_line"`
	CallLine   int    `json:"call_line" yaml:"call_line"`
	CallText   string `json:"call_text" yaml:"call_text"`
	Language   string `json:"language" yaml:"language"`
}

// CallerResult aggregates deterministic 1-hop caller matches across scanned files.
type CallerResult struct {
	Symbol       string        `json:"symbol" yaml:"symbol"`
	Callers      []CallerMatch `json:"callers" yaml:"callers"`
	TotalCalls   int           `json:"total_calls" yaml:"total_calls"`
	FilesScanned int           `json:"files_scanned" yaml:"files_scanned"`
}

// FindCallers resolves 1-hop callers of symbol across all supported polyglot AST
// languages (Go, C, C++, Rust, Java, Python, TypeScript, Vue.js, and React).
// Each non-definition code reference to symbol is mapped to its nearest enclosing
// function, method, or constructor declaration in the same file.
func (e *Engine) FindCallers(opts SearchOptions, symbol string) (*CallerResult, error) {
	sym := strings.TrimSpace(symbol)
	if sym == "" {
		return nil, fmt.Errorf("symbol name required for --callers lookup")
	}

	targetRoot := e.projectRoot
	if opts.Path != "" {
		if filepath.IsAbs(opts.Path) {
			targetRoot = opts.Path
		} else {
			targetRoot = filepath.Join(e.projectRoot, opts.Path)
		}
	}

	if len(opts.FileExtensions) == 0 {
		opts.FileExtensions = SupportedASTExtensions()
	}

	files, err := CollectFiles(targetRoot, opts)
	if err != nil {
		return nil, err
	}
	filesScanned := len(files)

	if len(files) > 0 && len(sym) >= trigramMinQueryLen && (opts.UseIndex || len(files) > trigramCacheThreshold) {
		files = e.filterFilesWithTrigramIndex(files, sym, opts)
	}

	numWorkers := searchWorkerCount()
	fileCh := make(chan string, 64)
	var (
		wg      sync.WaitGroup
		mu      sync.Mutex
		stopped int32
		callers []CallerMatch
	)

	ctx := context.Background()
	for w := 0; w < numWorkers; w++ {
		wg.Add(1)
		goroutinelabels.NewGoroutine("search_callers_worker", "parallel polyglot 1-hop caller lookup").StartSimple(func() {
			defer wg.Done()
			for path := range fileCh {
				if atomic.LoadInt32(&stopped) != 0 {
					continue
				}

				data, readErr := fileutil.ReadFile(path)
				if readErr != nil || IsBinary(data) {
					continue
				}

				if !containsWholeWordToken(data, sym, opts.CaseInsensitive) {
					continue
				}

				relPath, relErr := filepath.Rel(e.projectRoot, path)
				if relErr != nil {
					relPath = path
				}

				fileCallers, findErr := findCallersInFile(path, relPath, data, opts, sym)
				if findErr != nil || len(fileCallers) == 0 {
					continue
				}

				mu.Lock()
				callers = append(callers, fileCallers...)
				mu.Unlock()
			}
		})
	}

	dispatchFilesAndWait(ctx, files, fileCh, &wg, &stopped, "search_callers.wait")

	callers = dedupeAndSortCallers(callers)
	totalCalls := len(callers)
	if opts.MaxMatches > 0 && len(callers) > opts.MaxMatches {
		callers = callers[:opts.MaxMatches]
	}

	return &CallerResult{
		Symbol:       sym,
		Callers:      callers,
		TotalCalls:   totalCalls,
		FilesScanned: filesScanned,
	}, nil
}

func findCallersInFile(filePath, displayPath string, data []byte, opts SearchOptions, symbol string) ([]CallerMatch, error) {
	allDecls, err := ASTSearchFile(filePath, data, SearchOptions{
		Mode: ModeAST,
	})
	if err != nil || len(allDecls) == 0 {
		return nil, err
	}

	lines := bytes.Split(data, []byte("\n"))
	ext := strings.ToLower(filepath.Ext(filePath))
	maskedLines := maskNonCodeLines(ext, lines)
	computeDeclEndLines(ext, maskedLines, allDecls)

	defLines := make(map[int]bool)
	callableDecls := make([]Match, 0, len(allDecls))
	for _, decl := range allDecls {
		if matchRefSymbolName(decl.SymbolName, symbol, opts.CaseInsensitive) {
			defLines[decl.Line] = true
		}
		if isCallableDeclKind(decl.SymbolKind) {
			callableDecls = append(callableDecls, decl)
		}
	}
	if len(callableDecls) == 0 {
		return nil, nil
	}

	lang := languageForExtension(ext)
	var matches []CallerMatch

	for i, masked := range maskedLines {
		lineNo := i + 1
		if defLines[lineNo] {
			continue
		}

		col := findWholeWordToken(masked, symbol, opts.CaseInsensitive)
		if col < 0 {
			continue
		}

		enclosing, ok := findEnclosingCallable(callableDecls, ext, masked, lineNo, col)
		if !ok {
			continue
		}

		callText := strings.TrimSpace(string(lines[i]))
		if len(callText) > 500 {
			callText = callText[:500] + " ... [truncated]"
		}

		matches = append(matches, CallerMatch{
			File:       displayPath,
			CallerName: formatCallerName(enclosing),
			CallerKind: classifyCallerKind(enclosing),
			CallerLine: enclosing.Line,
			CallLine:   lineNo,
			CallText:   callText,
			Language:   lang,
		})
	}

	return matches, nil
}

func isCallableDeclKind(kind string) bool {
	switch strings.ToLower(kind) {
	case "func", "method", "constructor":
		return true
	default:
		return false
	}
}

func classifyCallerKind(decl Match) string {
	kind := strings.ToLower(decl.SymbolKind)
	if kind == "method" {
		if decl.SymbolName == "constructor" || decl.SymbolName == "__init__" || (decl.Receiver != "" && decl.SymbolName == decl.Receiver) {
			return "constructor"
		}
	}
	return kind
}

func formatCallerName(decl Match) string {
	if decl.Receiver != "" {
		return decl.Receiver + "." + decl.SymbolName
	}
	return decl.SymbolName
}

// findEnclosingCallable returns the narrowest function, method, or constructor
// declaration enclosing lineNo (and, for single-line functions, where col falls
// within the inline body).
func findEnclosingCallable(decls []Match, ext string, maskedLine []byte, lineNo, col int) (Match, bool) {
	bestSpan := -1
	var best Match

	for _, d := range decls {
		if d.Line > lineNo || d.EndLine < lineNo {
			continue
		}
		if d.Line == lineNo {
			if d.EndLine != lineNo || !isInlineBodyColumn(ext, maskedLine, col) {
				continue
			}
		}
		span := d.EndLine - d.Line
		if bestSpan < 0 || span < bestSpan || (span == bestSpan && d.Line > best.Line) {
			bestSpan = span
			best = d
		}
	}

	if bestSpan < 0 {
		return Match{}, false
	}
	return best, true
}

func isInlineBodyColumn(ext string, maskedLine []byte, col int) bool {
	if ext == ".py" {
		if idx := bytes.IndexByte(maskedLine, ':'); idx >= 0 && col > idx {
			return true
		}
		return false
	}
	if idx := bytes.Index(maskedLine, []byte("=>")); idx >= 0 && col > idx+1 {
		return true
	}
	if idx := bytes.IndexByte(maskedLine, '{'); idx >= 0 && col > idx {
		return true
	}
	return false
}

func dedupeAndSortCallers(callers []CallerMatch) []CallerMatch {
	if len(callers) == 0 {
		return nil
	}

	sort.Slice(callers, func(i, j int) bool {
		if callers[i].File != callers[j].File {
			return callers[i].File < callers[j].File
		}
		if callers[i].CallerLine != callers[j].CallerLine {
			return callers[i].CallerLine < callers[j].CallerLine
		}
		if callers[i].CallLine != callers[j].CallLine {
			return callers[i].CallLine < callers[j].CallLine
		}
		return callers[i].CallerName < callers[j].CallerName
	})

	type callerKey struct {
		file       string
		callerLine int
		callLine   int
	}
	seen := make(map[callerKey]struct{}, len(callers))
	out := make([]CallerMatch, 0, len(callers))
	for _, c := range callers {
		k := callerKey{
			file:       c.File,
			callerLine: c.CallerLine,
			callLine:   c.CallLine,
		}
		if _, exists := seen[k]; exists {
			continue
		}
		seen[k] = struct{}{}
		out = append(out, c)
	}
	return out
}

func languageForExtension(ext string) string {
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
	case ".kt", ".kts":
		return "kotlin"
	case ".swift":
		return "swift"
	case ".py":
		return "python"
	case ".ts":
		return "typescript"
	case ".tsx", ".jsx":
		return "react"
	case ".js", ".mjs", ".cjs":
		return "javascript"
	case ".vue":
		return "vue"
	case ".rb":
		return "ruby"
	case ".sh", ".bash", ".zsh":
		return "shell"
	default:
		return strings.TrimPrefix(strings.ToLower(ext), ".")
	}
}
