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
	_ = fileutil.EnsureDir(filepath.Dir(cachePath))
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
		idx, _ := e.loadOrBuildIndexWithCollected(opts, targetRoot, collected)
		if idx != nil {
			candidates := idx.FilterCandidates(opts.Query)
			candidateMap := make(map[string]bool, len(candidates))
			for _, c := range candidates {
				candidateMap[filepath.Clean(c)] = true
				if abs, err := filepath.Abs(c); err == nil {
					candidateMap[abs] = true
				}
			}
			var filtered []string
			for _, f := range files {
				cleanF := filepath.Clean(f)
				absF, _ := filepath.Abs(f)
				if candidateMap[cleanF] || candidateMap[absF] {
					filtered = append(filtered, f)
				}
			}
			files = filtered
		}
	}

	// Construct line matcher
	lowerQuery := []byte(strings.ToLower(opts.Query))
	exactQuery := []byte(opts.Query)

	matcher := func(line []byte) (int, int, bool) {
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

		if opts.WordMatch {
			if !IsWordBoundary(line, idx, idx+len(q)) {
				return 0, 0, false
			}
		}

		return idx, idx + len(q), true
	}

	// Fast pre-filter to reject non-matching files without line-by-line scanning
	var quickFileMatch func(data []byte) bool
	if opts.Query != "" {
		if queryRegex != nil {
			quickFileMatch = queryRegex.Match
		} else if opts.CaseInsensitive {
			pattern := "(?i)" + regexp.QuoteMeta(opts.Query)
			if opts.WordMatch {
				pattern = `\b` + pattern + `\b`
			}
			if re, err := regexp.Compile(pattern); err == nil {
				quickFileMatch = re.Match
			}
		} else if opts.WordMatch {
			pattern := `\b` + regexp.QuoteMeta(opts.Query) + `\b`
			if re, err := regexp.Compile(pattern); err == nil {
				quickFileMatch = re.Match
			}
		} else {
			quickFileMatch = func(data []byte) bool {
				return bytes.Contains(data, exactQuery)
			}
		}
	}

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

				data, err := fileutil.ReadFile(path)
				if err != nil || IsBinary(data) {
					continue
				}

				if quickFileMatch != nil && !quickFileMatch(data) {
					continue
				}

				relPath, err := filepath.Rel(e.projectRoot, path)
				if err != nil {
					relPath = path
				}

				if opts.FilesWithMatches {
					if !hasLineMatch(data, matcher) {
						continue
					}
					state.matchesMu.Lock()
					state.appendFileMatch(relPath, 1, opts)
					state.matchesMu.Unlock()
					continue
				}

				if opts.Count {
					matchCount := countLineMatches(data, matcher)
					if matchCount == 0 {
						continue
					}
					state.matchesMu.Lock()
					state.appendFileMatch(relPath, matchCount, opts)
					state.matchesMu.Unlock()
					continue
				}

				fileMatches := LineSearch(relPath, data, matcher, opts.ContextLines)
				if len(fileMatches) == 0 {
					continue
				}

				state.matchesMu.Lock()
				for _, m := range fileMatches {
					if len(m.LineContent) > 500 {
						m.LineContent = m.LineContent[:500] + " ... [truncated]"
					}
					if !state.appendMatch(m, opts) {
						break
					}
				}
				state.matchesMu.Unlock()
			}
		})
	}

	dispatchFilesAndWait(ctx, files, state.fileCh, &state.wg, &state.stopped, "search.wait")
	finalizeSearchResult(state.result, atomic.LoadInt64(&state.accumulatedBytes), opts, start)
	return state.result, nil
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
					state.appendFileMatch(relPath, len(astMatches), opts)
					state.matchesMu.Unlock()
					continue
				}

				state.matchesMu.Lock()
				for _, m := range astMatches {
					m.File = relPath
					if len(m.LineContent) > 500 {
						m.LineContent = m.LineContent[:500] + " ... [truncated]"
					}
					if !state.appendMatch(m, opts) {
						break
					}
				}
				state.matchesMu.Unlock()
			}
		})
	}

	dispatchFilesAndWait(ctx, files, state.fileCh, &state.wg, &state.stopped, "search_ast.wait")
	finalizeSearchResult(state.result, atomic.LoadInt64(&state.accumulatedBytes), opts, start)
	return state.result, nil
}

type searchExecutionState struct {
	result           *SearchResult
	matchesMu        sync.Mutex
	totalMatches     int32
	accumulatedBytes int64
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

func (s *searchExecutionState) reserveBudget(deltaBytes int, opts SearchOptions) (int64, bool) {
	curBytes := atomic.LoadInt64(&s.accumulatedBytes)
	curCount := atomic.LoadInt32(&s.totalMatches)
	if curCount == 0 {
		deltaBytes += EnvelopePayloadBytes(opts.OutputFormat)
	}
	nextBytes := curBytes + int64(deltaBytes)
	nextTokens := EstimateTokensFromBytes(int(nextBytes))

	if opts.MaxTokens > 0 && nextTokens > opts.MaxTokens {
		s.result.Truncated = true
		s.result.TruncateReason = "max_tokens"
		atomic.StoreInt32(&s.stopped, 1)
		return 0, false
	}

	if opts.MaxMatches > 0 && int(curCount) >= opts.MaxMatches {
		s.result.Truncated = true
		s.result.TruncateReason = "max_matches"
		atomic.StoreInt32(&s.stopped, 1)
		return 0, false
	}

	return nextBytes, true
}

func (s *searchExecutionState) appendMatch(m Match, opts SearchOptions) bool {
	_, fileSeen := s.seenFiles[m.File]
	deltaBytes := EstimateMatchPayloadBytes(m, opts.OutputFormat, !fileSeen)
	nextBytes, ok := s.reserveBudget(deltaBytes, opts)
	if !ok {
		return false
	}

	s.seenFiles[m.File] = struct{}{}
	atomic.StoreInt64(&s.accumulatedBytes, nextBytes)
	atomic.AddInt32(&s.totalMatches, 1)
	s.result.Matches = append(s.result.Matches, m)
	return true
}

func (s *searchExecutionState) appendFileMatch(file string, count int, opts SearchOptions) bool {
	if _, alreadySeen := s.seenFiles[file]; alreadySeen {
		return true
	}

	deltaBytes := estimateFileSummaryBytes(file, count, opts)
	nextBytes, ok := s.reserveBudget(deltaBytes, opts)
	if !ok {
		return false
	}

	s.seenFiles[file] = struct{}{}
	atomic.StoreInt64(&s.accumulatedBytes, nextBytes)
	atomic.AddInt32(&s.totalMatches, 1)
	if opts.FilesWithMatches {
		s.result.Files = append(s.result.Files, file)
	} else if opts.Count {
		s.result.FileCounts = append(s.result.FileCounts, FileMatchCount{
			File:  file,
			Count: count,
		})
	}
	return true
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
			break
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

func finalizeSearchResult(result *SearchResult, accumulatedBytes int64, opts SearchOptions, start time.Time) {
	if opts.FilesWithMatches {
		sort.Strings(result.Files)
		result.TotalFiles = len(result.Files)
		result.TotalMatches = len(result.Files)
		if strings.EqualFold(strings.TrimSpace(opts.OutputFormat), "compact") {
			result.EstimatedTokens = EstimateTokensFromBytes(len(FormatFilesWithMatches(result)))
		} else {
			result.EstimatedTokens = EstimateTokensFromBytes(int(accumulatedBytes))
		}
	} else if opts.Count {
		sort.Slice(result.FileCounts, func(i, j int) bool {
			return result.FileCounts[i].File < result.FileCounts[j].File
		})
		result.TotalFiles = len(result.FileCounts)
		total := 0
		for _, fc := range result.FileCounts {
			total += fc.Count
		}
		result.TotalMatches = total
		if strings.EqualFold(strings.TrimSpace(opts.OutputFormat), "compact") {
			result.EstimatedTokens = EstimateTokensFromBytes(len(FormatFileCounts(result)))
		} else {
			result.EstimatedTokens = EstimateTokensFromBytes(int(accumulatedBytes))
		}
	} else if strings.EqualFold(strings.TrimSpace(opts.OutputFormat), "compact") {
		if result.Truncated && opts.MaxTokens > 0 {
			for len(result.Matches) > 0 && EstimateTokensFromBytes(len(FormatCompact(result))) > opts.MaxTokens {
				result.Matches = result.Matches[:len(result.Matches)-1]
			}
		}
		result.TotalMatches = len(result.Matches)
		result.EstimatedTokens = EstimateTokensFromBytes(len(FormatCompact(result)))
	} else {
		result.TotalMatches = len(result.Matches)
		result.EstimatedTokens = EstimateTokensFromBytes(int(accumulatedBytes))
	}
	result.Duration = time.Since(start)
	result.DurationMs = float64(result.Duration.Microseconds()) / 1000.0
}
