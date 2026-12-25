package search

import (
	"bytes"
	"context"
	"fmt"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/logging"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	// trigramIndexMinFiles is the minimum candidate file count before automatic trigram indexing kicks in.
	trigramIndexMinFiles = 50
)

// Engine is the central in-process search orchestrator.
type Engine struct {
	projectRoot string
	cachedIndex *TrigramIndex
	indexMu     sync.RWMutex
}

// NewEngine constructs a new search Engine rooted at projectRoot.
func NewEngine(projectRoot string) *Engine {
	return &Engine{
		projectRoot: filepath.Clean(projectRoot),
	}
}

// CachePath returns the persistent on-disk path for the cached trigram index.
func (e *Engine) CachePath() string {
	return resolveTrigramCachePath(e.projectRoot)
}

func (e *Engine) resolveRoot(optPath string) string {
	root := e.projectRoot
	if optPath != "" {
		if filepath.IsAbs(optPath) {
			root = optPath
		} else {
			root = filepath.Join(e.projectRoot, optPath)
		}
	}
	return filepath.Clean(root)
}

func isPathWithinRoot(cleanPath, cleanRoot string) bool {
	if cleanPath == cleanRoot {
		return true
	}
	rel, err := filepath.Rel(cleanRoot, cleanPath)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func (e *Engine) buildPruneScope(targetRoot string, opts SearchOptions) func(cleanPath string) bool {
	cleanTarget := filepath.Clean(targetRoot)
	cleanProject := filepath.Clean(e.projectRoot)
	if cleanTarget == cleanProject && len(opts.FileExtensions) == 0 && len(opts.ExcludePatterns) == 0 && len(opts.IncludePatterns) == 0 {
		return nil // full workspace walk: prune any missing cached file
	}
	return func(cleanPath string) bool {
		if !isPathWithinRoot(cleanPath, cleanTarget) || !MatchExtension(cleanPath, opts.FileExtensions) {
			return false
		}
		if len(opts.ExcludePatterns) > 0 || len(opts.IncludePatterns) > 0 {
			relPath, err := filepath.Rel(cleanTarget, cleanPath)
			if err != nil {
				relPath = cleanPath
			}
			if len(opts.IncludePatterns) > 0 && !matchesIncludePattern(relPath, opts.IncludePatterns) {
				return false
			}
			if len(opts.ExcludePatterns) > 0 && matchesExcludePattern(relPath, opts.ExcludePatterns) {
				return false
			}
		}
		return true
	}
}

func (e *Engine) persistIndex(idx *TrigramIndex) (string, int64) {
	if e.projectRoot == "" || idx == nil {
		return "", 0
	}
	cachePath := e.CachePath()
	if err := fileutil.EnsureDir(filepath.Dir(cachePath)); err != nil {
		logging.LogSwallowedError(err)
	}
	if saveErr := idx.SaveToFile(cachePath); saveErr == nil {
		if info, statErr := fileutil.Stat(cachePath); statErr == nil {
			return cachePath, info.Size()
		}
	}
	return cachePath, 0
}

// BuildTrigramIndex explicitly builds and caches an in-memory and on-disk trigram index.
func (e *Engine) BuildTrigramIndex(opts SearchOptions) error {
	_, err := e.BuildTrigramIndexStats(opts)
	return err
}

// BuildTrigramIndexStats builds and caches the trigram index and returns cold-build cost telemetry
// (indexed file count, wall-clock duration in milliseconds, and persisted index disk footprint in bytes).
func (e *Engine) BuildTrigramIndexStats(opts SearchOptions) (IndexBuildStats, error) {
	start := time.Now()
	var stats IndexBuildStats

	root := e.resolveRoot(opts.Path)

	collected, err := collectFilesWithMeta(root, opts)
	if err != nil {
		return stats, err
	}

	idx, err := buildIndexFromCollected(collected)
	if err != nil {
		return stats, err
	}

	e.indexMu.Lock()
	e.cachedIndex = idx
	e.indexMu.Unlock()

	stats.IndexedFiles = len(collected)
	stats.CachePath, stats.IndexBytes = e.persistIndex(idx)
	stats.BuildDurationMs = float64(time.Since(start).Microseconds()) / 1000.0
	return stats, nil
}

// LoadOrBuildIndex loads the index from memory or disk cache, incrementally refreshes
// added/modified/deleted files, or builds and saves it if absent or legacy.
func (e *Engine) LoadOrBuildIndex(opts SearchOptions) (*TrigramIndex, error) {
	root := e.resolveRoot(opts.Path)
	collected, err := collectFilesWithMeta(root, opts)
	if err != nil {
		return nil, err
	}
	return e.loadOrBuildIndexWithCollected(opts, root, collected)
}

func (e *Engine) loadOrBuildIndexWithCollected(opts SearchOptions, targetRoot string, collected []collectedFile) (*TrigramIndex, error) {
	e.indexMu.RLock()
	idx := e.cachedIndex
	e.indexMu.RUnlock()

	if idx == nil && e.projectRoot != "" {
		cachePath := e.CachePath()
		if fileutil.Exists(cachePath) {
			if loaded, err := LoadIndexFromFile(cachePath); err == nil && loaded != nil {
				e.indexMu.Lock()
				e.cachedIndex = loaded
				idx = loaded
				e.indexMu.Unlock()
			}
		}
	}

	if idx == nil {
		built, err := buildIndexFromCollected(collected)
		if err != nil {
			return nil, err
		}
		e.indexMu.Lock()
		e.cachedIndex = built
		e.indexMu.Unlock()
		e.persistIndex(built)
		return built, nil
	}

	pruneScope := e.buildPruneScope(targetRoot, opts)
	changed, err := idx.Refresh(collected, pruneScope)
	if err != nil {
		return nil, err
	}
	if changed {
		e.persistIndex(idx)
	}
	return idx, nil
}

// Search executes an in-process search adhering to the provided options.
func (e *Engine) Search(ctx context.Context, opts SearchOptions) (*SearchResult, error) {
	start := time.Now()

	if opts.FilesWithMatches && opts.Count {
		return nil, fmt.Errorf("-l/--files-with-matches and -c/--count cannot be combined; choose one")
	}
	if err := validateExcludePatterns(opts.ExcludePatterns); err != nil {
		return nil, err
	}
	if err := validateIncludePatterns(opts.IncludePatterns); err != nil {
		return nil, err
	}
	if len(opts.Languages) > 0 {
		langExts, langErr := ExtensionsForLanguages(opts.Languages)
		if langErr != nil {
			return nil, langErr
		}
		opts.FileExtensions = append(append([]string(nil), opts.FileExtensions...), langExts...)
	}

	// Default fallbacks
	if opts.MaxMatches <= 0 {
		opts.MaxMatches = DefaultMaxMatches
	}
	if opts.MaxTokens < 0 {
		opts.MaxTokens = 0
	}

	targetRoot := e.projectRoot
	if opts.Path != "" {
		if filepath.IsAbs(opts.Path) {
			targetRoot = opts.Path
		} else {
			targetRoot = filepath.Join(e.projectRoot, opts.Path)
		}
	}

	// Validate query regex if requested
	var queryRegex *regexp.Regexp
	if opts.Regex && opts.Query != "" {
		pattern := opts.Query
		if opts.CaseInsensitive {
			pattern = "(?i)" + pattern
		}
		if opts.WordMatch {
			pattern = `\b` + pattern + `\b`
		}
		re, err := regexp.Compile(pattern)
		if err != nil {
			return nil, fmt.Errorf("invalid search regular expression: %w", err)
		}
		queryRegex = re
	}

	if opts.Mode == ModeRefs || opts.RefsSymbol != "" {
		sym := strings.TrimSpace(opts.RefsSymbol)
		if sym == "" {
			sym = strings.TrimSpace(opts.Query)
		}
		if sym == "" {
			return nil, fmt.Errorf("symbol name required for --refs lookup")
		}
		opts.Mode = ModeRefs
		opts.RefsSymbol = sym
		if len(opts.FileExtensions) == 0 {
			opts.FileExtensions = SupportedASTExtensions()
		}
		return e.searchRefs(ctx, targetRoot, opts, start)
	}

	if opts.Mode == ModeAST {
		// Polyglot AST search supports Go, C, C++, Rust, Java, Python, TypeScript, Vue.js, and React
		if len(opts.FileExtensions) == 0 {
			opts.FileExtensions = SupportedASTExtensions()
		}
		return e.searchAST(ctx, targetRoot, opts, start)
	}

	return e.searchText(ctx, targetRoot, opts, queryRegex, start)
}

func (e *Engine) searchText(ctx context.Context, targetRoot string, opts SearchOptions, queryRegex *regexp.Regexp, start time.Time) (*SearchResult, error) {
	collected, err := collectFilesWithMeta(targetRoot, opts)
	if err != nil {
		return nil, err
	}
	files := make([]string, len(collected))
	for i, cf := range collected {
		files[i] = cf.path
	}

	// If trigram index is enabled or query is candidate-filterable (len >= 3 and not regex), narrow candidate files
	if len(files) > trigramIndexMinFiles && (opts.UseIndex || len(opts.Query) >= trigramMinQueryLen) && !opts.Regex && len(opts.Query) >= trigramMinQueryLen {
		files = e.filterCandidateFilesWithIndex(opts, targetRoot, collected, files)
	}

	matcher := buildTextLineMatcher(opts, queryRegex)
	quickFileMatch := buildQuickFileMatcher(opts, queryRegex)
	state := newSearchExecutionState(len(files), 128)

	for w := 0; w < state.numWorkers; w++ {
		state.wg.Add(1)
		goroutinelabels.NewGoroutine("search_worker", "parallel trigram and text search").StartSimple(func() {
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
				e.processTextSearchFile(path, opts, quickFileMatch, matcher, state)
			}
		})
	}

	dispatchFilesAndWait(ctx, files, state.fileCh, &state.wg, &state.stopped, "search.wait")
	state.finalize(opts, start, sortMatchesDeterministically)
	return state.result, nil
}

func (e *Engine) filterCandidateFilesWithIndex(opts SearchOptions, targetRoot string, collected []collectedFile, files []string) []string {
	idx, idxErr := e.loadOrBuildIndexWithCollected(opts, targetRoot, collected)
	if idxErr != nil {
		logging.LogSwallowedError(idxErr)
	}
	return narrowFilesByTrigramCandidates(idx, opts.Query, files)
}

func buildTextLineMatcher(opts SearchOptions, queryRegex *regexp.Regexp) func([]byte) (int, int, bool) {
	lowerQuery := []byte(strings.ToLower(opts.Query))
	exactQuery := []byte(opts.Query)
	return func(line []byte) (int, int, bool) {
		if opts.Query == "" {
			return 0, 0, false
		}
		if queryRegex != nil {
			loc := queryRegex.FindIndex(line)
			if loc == nil {
				return 0, 0, false
			}
			return loc[0], loc[1], true
		}

		searchIn := line
		q := exactQuery
		if opts.CaseInsensitive {
			searchIn = bytes.ToLower(line)
			q = lowerQuery
		}

		idx := bytes.Index(searchIn, q)
		if idx == -1 {
			return 0, 0, false
		}
		if opts.WordMatch && !IsWordBoundary(line, idx, idx+len(q)) {
			return 0, 0, false
		}
		return idx, idx + len(q), true
	}
}

func buildQuickFileMatcher(opts SearchOptions, queryRegex *regexp.Regexp) func([]byte) bool {
	if opts.Query == "" {
		return nil
	}
	if queryRegex != nil {
		return queryRegex.Match
	}
	if opts.CaseInsensitive {
		pattern := "(?i)" + regexp.QuoteMeta(opts.Query)
		if opts.WordMatch {
			pattern = `\b` + pattern + `\b`
		}
		if re, err := regexp.Compile(pattern); err == nil {
			return re.Match
		}
		return nil
	}
	if opts.WordMatch {
		pattern := `\b` + regexp.QuoteMeta(opts.Query) + `\b`
		if re, err := regexp.Compile(pattern); err == nil {
			return re.Match
		}
		return nil
	}
	exactQuery := []byte(opts.Query)
	return func(data []byte) bool {
		return bytes.Contains(data, exactQuery)
	}
}

func (e *Engine) processTextSearchFile(
	path string,
	opts SearchOptions,
	quickFileMatch func([]byte) bool,
	matcher func([]byte) (int, int, bool),
	state *searchExecutionState,
) {
	data, err := fileutil.ReadFile(path)
	if err != nil || IsBinary(data) {
		return
	}
	if quickFileMatch != nil && !quickFileMatch(data) {
		return
	}

	relPath, err := filepath.Rel(e.projectRoot, path)
	if err != nil {
		relPath = path
	}

	if opts.FilesWithMatches {
		if !hasLineMatch(data, matcher) {
			return
		}
		state.matchesMu.Lock()
		state.collectFileMatch(relPath, 1, opts)
		state.matchesMu.Unlock()
		return
	}

	if opts.Count {
		matchCount := countLineMatches(data, matcher)
		if matchCount == 0 {
			return
		}
		state.matchesMu.Lock()
		state.collectFileMatch(relPath, matchCount, opts)
		state.matchesMu.Unlock()
		return
	}

	fileMatches := LineSearch(relPath, data, matcher, opts.ContextLines)
	if len(fileMatches) == 0 {
		return
	}
	for i := range fileMatches {
		if len(fileMatches[i].LineContent) > 500 {
			fileMatches[i].LineContent = fileMatches[i].LineContent[:500] + " ... [truncated]"
		}
	}
	state.matchesMu.Lock()
	state.collectedMatches = append(state.collectedMatches, fileMatches...)
	state.matchesMu.Unlock()
}

func (e *Engine) searchAST(ctx context.Context, targetRoot string, opts SearchOptions, start time.Time) (*SearchResult, error) {
	files, err := CollectFiles(targetRoot, opts)
	if err != nil {
		return nil, err
	}

	state := newSearchExecutionState(len(files), 64)

	for w := 0; w < state.numWorkers; w++ {
		state.wg.Add(1)
		goroutinelabels.NewGoroutine("search_ast_worker", "parallel AST symbol search").StartSimple(func() {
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

				// If searching for a specific symbol or receiver, skip files that don't contain the token
				targetSymbol := opts.Query
				if targetSymbol == "" && opts.ASTReceiver != "" {
					targetSymbol = opts.ASTReceiver
				}
				if targetSymbol != "" {
					data, err := fileutil.ReadFile(path)
					if err != nil || IsBinary(data) || !bytes.Contains(data, []byte(targetSymbol)) {
						continue
					}
				}

				relPath, err := filepath.Rel(e.projectRoot, path)
				if err != nil {
					relPath = path
				}

				astMatches, err := ASTSearchFile(path, nil, opts)
				if err != nil || len(astMatches) == 0 {
					continue
				}

				if opts.FilesWithMatches || opts.Count {
					state.matchesMu.Lock()
					state.collectFileMatch(relPath, len(astMatches), opts)
					state.matchesMu.Unlock()
					continue
				}

				for i := range astMatches {
					astMatches[i].File = relPath
					if len(astMatches[i].LineContent) > 500 {
						astMatches[i].LineContent = astMatches[i].LineContent[:500] + " ... [truncated]"
					}
				}
				state.matchesMu.Lock()
				state.collectedMatches = append(state.collectedMatches, astMatches...)
				state.matchesMu.Unlock()
			}
		})
	}

	dispatchFilesAndWait(ctx, files, state.fileCh, &state.wg, &state.stopped, "search_ast.wait")
	state.finalize(opts, start, sortMatchesDeterministically)
	return state.result, nil
}

type searchExecutionState struct {
	result           *SearchResult
	matchesMu        sync.Mutex
	collectedMatches []Match
	collectedFiles   []string
	collectedCounts  []FileMatchCount
	seenFiles        map[string]struct{}
	stopped          int32
	numWorkers       int
	fileCh           chan string
	wg               sync.WaitGroup
}

func newSearchExecutionState(fileCount, chanBuf int) *searchExecutionState {
	return &searchExecutionState{
		result: &SearchResult{
			FilesSearched: fileCount,
		},
		seenFiles:  make(map[string]struct{}),
		numWorkers: searchWorkerCount(),
		fileCh:     make(chan string, chanBuf),
	}
}

func (s *searchExecutionState) collectFileMatch(file string, count int, opts SearchOptions) {
	if _, alreadySeen := s.seenFiles[file]; alreadySeen {
		return
	}
	s.seenFiles[file] = struct{}{}
	if opts.FilesWithMatches {
		s.collectedFiles = append(s.collectedFiles, file)
	} else if opts.Count {
		s.collectedCounts = append(s.collectedCounts, FileMatchCount{
			File:  file,
			Count: count,
		})
	}
}

func normalizeMatchPath(path string) string {
	return filepath.ToSlash(filepath.Clean(path))
}

func sortMatchesDeterministically(matches []Match) {
	sort.SliceStable(matches, func(i, j int) bool {
		a, b := matches[i], matches[j]
		if cmp := compareMatchLocation(a, b); cmp != 0 {
			return cmp < 0
		}
		if a.EndLine != b.EndLine {
			return a.EndLine < b.EndLine
		}
		if a.SymbolKind != b.SymbolKind {
			return a.SymbolKind < b.SymbolKind
		}
		if a.SymbolName != b.SymbolName {
			return a.SymbolName < b.SymbolName
		}
		return a.LineContent < b.LineContent
	})
}

func reserveItemBudget(curBytes int64, curCount int, deltaBytes int, opts SearchOptions, result *SearchResult) (int64, bool) {
	if curCount == 0 {
		deltaBytes += EnvelopePayloadBytes(opts.OutputFormat)
	}
	nextBytes := curBytes + int64(deltaBytes)
	nextTokens := EstimateTokensFromBytes(int(nextBytes))

	if opts.MaxTokens > 0 && nextTokens > opts.MaxTokens {
		result.Truncated = true
		result.TruncateReason = "max_tokens"
		return curBytes, false
	}

	if opts.MaxMatches > 0 && curCount >= opts.MaxMatches {
		result.Truncated = true
		result.TruncateReason = "max_matches"
		return curBytes, false
	}

	return nextBytes, true
}

func (s *searchExecutionState) finalize(opts SearchOptions, start time.Time, sortMatches func([]Match)) {
	result := s.result

	switch {
	case opts.FilesWithMatches:
		s.finalizeFilesWithMatches(opts, result)
	case opts.Count:
		s.finalizeFileCounts(opts, result)
	default:
		s.finalizeMatches(opts, result, sortMatches)
	}

	result.Duration = time.Since(start)
	result.DurationMs = float64(result.Duration.Microseconds()) / 1000.0
}

func (s *searchExecutionState) finalizeFilesWithMatches(opts SearchOptions, result *SearchResult) {
	var accumulatedBytes int64
	sort.SliceStable(s.collectedFiles, func(i, j int) bool {
		return normalizeMatchPath(s.collectedFiles[i]) < normalizeMatchPath(s.collectedFiles[j])
	})
	kept := make([]string, 0, len(s.collectedFiles))
	for _, f := range s.collectedFiles {
		deltaBytes := estimateFileSummaryBytes(f, 1, opts)
		nextBytes, ok := reserveItemBudget(accumulatedBytes, len(kept), deltaBytes, opts, result)
		if !ok {
			break
		}
		accumulatedBytes = nextBytes
		kept = append(kept, f)
	}
	result.Files = kept
	result.TotalFiles = len(result.Files)
	result.TotalMatches = len(result.Files)
	if strings.EqualFold(strings.TrimSpace(opts.OutputFormat), "compact") {
		result.EstimatedTokens = EstimateTokensFromBytes(len(FormatFilesWithMatches(result)))
		return
	}
	result.EstimatedTokens = EstimateTokensFromBytes(int(accumulatedBytes))
}

func (s *searchExecutionState) finalizeFileCounts(opts SearchOptions, result *SearchResult) {
	var accumulatedBytes int64
	sort.SliceStable(s.collectedCounts, func(i, j int) bool {
		return normalizeMatchPath(s.collectedCounts[i].File) < normalizeMatchPath(s.collectedCounts[j].File)
	})
	kept := make([]FileMatchCount, 0, len(s.collectedCounts))
	for _, fc := range s.collectedCounts {
		deltaBytes := estimateFileSummaryBytes(fc.File, fc.Count, opts)
		nextBytes, ok := reserveItemBudget(accumulatedBytes, len(kept), deltaBytes, opts, result)
		if !ok {
			break
		}
		accumulatedBytes = nextBytes
		kept = append(kept, fc)
	}
	result.FileCounts = kept
	result.TotalFiles = len(result.FileCounts)
	total := 0
	for _, fc := range result.FileCounts {
		total += fc.Count
	}
	result.TotalMatches = total
	if strings.EqualFold(strings.TrimSpace(opts.OutputFormat), "compact") {
		result.EstimatedTokens = EstimateTokensFromBytes(len(FormatFileCounts(result)))
		return
	}
	result.EstimatedTokens = EstimateTokensFromBytes(int(accumulatedBytes))
}

func (s *searchExecutionState) finalizeMatches(opts SearchOptions, result *SearchResult, sortMatches func([]Match)) {
	var accumulatedBytes int64
	if sortMatches != nil {
		sortMatches(s.collectedMatches)
	}
	result.TotalMatches = len(s.collectedMatches)
	result.TotalFiles = countUniqueMatchFiles(s.collectedMatches)

	seenFiles := make(map[string]struct{})
	kept := make([]Match, 0, len(s.collectedMatches))
	for _, m := range s.collectedMatches {
		_, fileSeen := seenFiles[m.File]
		deltaBytes := EstimateMatchPayloadBytes(m, opts.OutputFormat, !fileSeen)
		nextBytes, ok := reserveItemBudget(accumulatedBytes, len(kept), deltaBytes, opts, result)
		if !ok {
			break
		}
		seenFiles[m.File] = struct{}{}
		accumulatedBytes = nextBytes
		kept = append(kept, m)
	}
	result.Matches = kept

	if strings.EqualFold(strings.TrimSpace(opts.OutputFormat), "compact") {
		if result.Truncated && opts.MaxTokens > 0 {
			for len(result.Matches) > 0 && EstimateTokensFromBytes(len(FormatCompact(result))) > opts.MaxTokens {
				result.Matches = result.Matches[:len(result.Matches)-1]
			}
		}
		result.EstimatedTokens = EstimateTokensFromBytes(len(FormatCompact(result)))
		return
	}
	result.EstimatedTokens = EstimateTokensFromBytes(int(accumulatedBytes))
}

func hasLineMatch(data []byte, matcher func(line []byte) (int, int, bool)) bool {
	for {
		idx := bytes.IndexByte(data, '\n')
		if idx == -1 {
			_, _, ok := matcher(data)
			return ok
		}
		if _, _, ok := matcher(data[:idx]); ok {
			return true
		}
		data = data[idx+1:]
	}
}

func countLineMatches(data []byte, matcher func(line []byte) (int, int, bool)) int {
	count := 0
	for {
		idx := bytes.IndexByte(data, '\n')
		if idx == -1 {
			if _, _, ok := matcher(data); ok {
				count++
			}
			return count
		}
		if _, _, ok := matcher(data[:idx]); ok {
			count++
		}
		data = data[idx+1:]
	}
}

func searchWorkerCount() int {
	numWorkers := runtime.GOMAXPROCS(0) * 2
	if numWorkers > 32 {
		return 32
	}
	if numWorkers < 2 {
		return 2
	}
	return numWorkers
}

func dispatchFilesAndWait(ctx context.Context, files []string, fileCh chan string, wg *sync.WaitGroup, stopped *int32, waitLabel string) {
	for _, f := range files {
		if atomic.LoadInt32(stopped) != 0 {
			break
		}
		select {
		case <-ctx.Done():
		case fileCh <- f:
		}
	}
	close(fileCh)

	waitDone := make(chan struct{})
	goroutinelabels.NewGoroutine(waitLabel, "wait for search workers").StartSimple(func() {
		wg.Wait()
		close(waitDone)
	})
	waitTimer := time.NewTimer(30 * time.Second)
	defer waitTimer.Stop()
	select {
	case <-waitDone:
	case <-ctx.Done():
		atomic.StoreInt32(stopped, 1)
		<-waitDone
	case <-waitTimer.C:
		atomic.StoreInt32(stopped, 1)
		<-waitDone
	}
}
