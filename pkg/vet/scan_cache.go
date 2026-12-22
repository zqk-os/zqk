package vet

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"

	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// ScanCacheStats reports read-only hit/miss counters for a RepoScanCache.
type ScanCacheStats struct {
	GoFileListHits    int64
	GoFileListMisses  int64
	GitFileListHits   int64
	GitFileListMisses int64
	FileReadHits      int64
	FileReadMisses    int64
	ASTParseHits      int64
	ASTParseMisses    int64
}

type resolvedScanPath struct {
	key        string
	displayRel string
	absPath    string
}

type astCacheKey struct {
	path string
	mode parser.Mode
}

type cachedFileList struct {
	once  sync.Once
	files []string
	err   error
}

type cachedFileBytes struct {
	once sync.Once
	data []byte
	err  error
}

type cachedParsedGoFile struct {
	once sync.Once
	fset *token.FileSet
	file *ast.File
	src  []byte
	err  error
}

// RepoScanCache caches repository file listings, file contents, and parsed Go ASTs
// across vet checks sharing a repository root. All methods are safe for concurrent
// use and tolerate a nil receiver by falling back to uncached operations.
type RepoScanCache struct {
	root string

	mu          sync.Mutex
	goFileLists map[string]*cachedFileList
	gitFiles    *cachedFileList
	files       map[string]*cachedFileBytes
	asts        map[astCacheKey]*cachedParsedGoFile
	stats       ScanCacheStats
}

// NewRepoScanCache creates a fresh thread-safe repository scan cache rooted at root.
func NewRepoScanCache(root string) *RepoScanCache {
	return &RepoScanCache{
		root:        root,
		goFileLists: make(map[string]*cachedFileList),
		files:       make(map[string]*cachedFileBytes),
		asts:        make(map[astCacheKey]*cachedParsedGoFile),
	}
}

// Root returns the repository root associated with the cache, or "" for a nil cache.
func (c *RepoScanCache) Root() string {
	if c == nil {
		return ""
	}
	return c.root
}

// GoFiles returns cached Go files matching scanDirs under the repository root.
func (c *RepoScanCache) GoFiles(scanDirs []string) ([]string, error) {
	if c == nil {
		return collectGoFiles(".", scanDirs)
	}

	key := normalizeScanDirsKey(scanDirs)
	c.mu.Lock()
	entry, ok := c.goFileLists[key]
	if ok {
		c.stats.GoFileListHits++
	} else {
		c.stats.GoFileListMisses++
		entry = &cachedFileList{}
		c.goFileLists[key] = entry
	}
	c.mu.Unlock()

	dirsCopy := slices.Clone(scanDirs)
	entry.once.Do(func() {
		entry.files, entry.err = collectGoFiles(c.root, dirsCopy)
	})

	if entry.err != nil {
		return nil, entry.err
	}
	return slices.Clone(entry.files), nil
}

// GitFiles returns cached git-tracked (or fallback walked) files under the repository root.
func (c *RepoScanCache) GitFiles() ([]string, error) {
	if c == nil {
		return collectGitFiles(".")
	}

	c.mu.Lock()
	entry := c.gitFiles
	if entry != nil {
		c.stats.GitFileListHits++
	} else {
		c.stats.GitFileListMisses++
		entry = &cachedFileList{}
		c.gitFiles = entry
	}
	c.mu.Unlock()

	entry.once.Do(func() {
		entry.files, entry.err = collectGitFiles(c.root)
	})

	if entry.err != nil {
		return nil, entry.err
	}
	return slices.Clone(entry.files), nil
}

// ReadFile returns a safe copy of the cached file contents for relPath.
func (c *RepoScanCache) ReadFile(relPath string) ([]byte, error) {
	if c == nil {
		return fileutil.ReadFile(relPath)
	}

	resolved := c.resolvePath(relPath)
	data, err := c.readFileEntry(resolved.key, resolved.absPath)
	if err != nil {
		return nil, err
	}
	return slices.Clone(data), nil
}

// ParseGoFile returns the cached token.FileSet, parsed *ast.File, and a safe copy
// of the source bytes for relPath under the requested parser mode.
func (c *RepoScanCache) ParseGoFile(relPath string, mode parser.Mode) (*token.FileSet, *ast.File, []byte, error) {
	if c == nil {
		src, err := fileutil.ReadFile(relPath)
		if err != nil {
			return nil, nil, nil, err
		}
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, filepath.ToSlash(relPath), src, mode)
		if err != nil {
			return nil, nil, src, err
		}
		return fset, file, src, nil
	}

	resolved := c.resolvePath(relPath)
	astKey := astCacheKey{path: resolved.key, mode: mode}

	c.mu.Lock()
	entry, ok := c.asts[astKey]
	if ok {
		c.stats.ASTParseHits++
	} else {
		c.stats.ASTParseMisses++
		entry = &cachedParsedGoFile{}
		c.asts[astKey] = entry
	}
	c.mu.Unlock()

	entry.once.Do(func() {
		src, readErr := c.readFileEntry(resolved.key, resolved.absPath)
		if readErr != nil {
			entry.err = readErr
			return
		}
		entry.src = src
		fset := token.NewFileSet()
		file, parseErr := parser.ParseFile(fset, resolved.displayRel, src, mode)
		if parseErr != nil {
			entry.err = parseErr
			return
		}
		entry.fset = fset
		entry.file = file
	})

	if entry.err != nil {
		return nil, nil, slices.Clone(entry.src), entry.err
	}
	return entry.fset, entry.file, slices.Clone(entry.src), nil
}

// Stats returns a snapshot of hit/miss counters for this cache.
func (c *RepoScanCache) Stats() ScanCacheStats {
	if c == nil {
		return ScanCacheStats{}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.stats
}

// evictPaths releases cached file bytes and parsed AST entries for paths while
// preserving hit/miss counters so long-running full-repository scans stay within
// the process memory limit.
func (c *RepoScanCache) evictPaths(paths []string) {
	if c == nil || len(paths) == 0 {
		return
	}
	keySet := make(map[string]struct{}, len(paths))
	for _, raw := range paths {
		keySet[c.resolvePath(raw).key] = struct{}{}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for key := range keySet {
		delete(c.files, key)
	}
	for astKey := range c.asts {
		if _, ok := keySet[astKey.path]; ok {
			delete(c.asts, astKey)
		}
	}
}

func (c *RepoScanCache) readFileEntry(key, absPath string) ([]byte, error) {
	c.mu.Lock()
	entry, ok := c.files[key]
	if ok {
		c.stats.FileReadHits++
	} else {
		c.stats.FileReadMisses++
		entry = &cachedFileBytes{}
		c.files[key] = entry
	}
	c.mu.Unlock()

	entry.once.Do(func() {
		entry.data, entry.err = fileutil.ReadFile(absPath)
	})

	return entry.data, entry.err
}

func (c *RepoScanCache) resolvePath(rawPath string) resolvedScanPath {
	if filepath.IsAbs(rawPath) {
		absPath := filepath.Clean(rawPath)
		if c != nil && c.root != "" {
			if rel, err := filepath.Rel(c.root, absPath); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
				displayRel := filepath.ToSlash(filepath.Clean(rel))
				return resolvedScanPath{key: displayRel, displayRel: displayRel, absPath: absPath}
			}
		}
		displayRel := filepath.ToSlash(absPath)
		return resolvedScanPath{key: displayRel, displayRel: displayRel, absPath: absPath}
	}

	cleanRel := filepath.ToSlash(filepath.Clean(rawPath))
	absPath := filepath.FromSlash(cleanRel)
	if c != nil && c.root != "" {
		absPath = filepath.Join(c.root, absPath)
	}
	return resolvedScanPath{key: cleanRel, displayRel: cleanRel, absPath: absPath}
}

func normalizeScanDirsKey(scanDirs []string) string {
	if len(scanDirs) == 0 {
		return ""
	}
	normalized := make([]string, 0, len(scanDirs))
	for _, dir := range scanDirs {
		d := strings.TrimSuffix(strings.TrimSpace(filepath.ToSlash(dir)), "/")
		if d == "" {
			continue
		}
		normalized = append(normalized, d)
	}
	if len(normalized) == 0 {
		return ""
	}
	sort.Strings(normalized)
	normalized = slices.Compact(normalized)
	return strings.Join(normalized, "\x00")
}

func cachedCollectGoFiles(root string, scanDirs []string, cache *RepoScanCache) ([]string, error) {
	if cache != nil {
		return cache.GoFiles(scanDirs)
	}
	return collectGoFiles(root, scanDirs)
}

func cachedReadFile(root, rawPath string, cache *RepoScanCache) ([]byte, error) {
	if cache != nil {
		return cache.ReadFile(rawPath)
	}
	abs := rawPath
	if !filepath.IsAbs(rawPath) && root != "" {
		abs = filepath.Join(root, rawPath)
	}
	return fileutil.ReadFile(abs)
}

func cachedParseGoFile(root, rawPath string, mode parser.Mode, cache *RepoScanCache) (*token.FileSet, *ast.File, []byte, error) {
	if cache != nil {
		return cache.ParseGoFile(rawPath, mode)
	}
	abs := rawPath
	if !filepath.IsAbs(rawPath) && root != "" {
		abs = filepath.Join(root, rawPath)
	}
	src, err := fileutil.ReadFile(abs)
	if err != nil {
		return nil, nil, nil, err
	}
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, filepath.ToSlash(rawPath), src, mode)
	if err != nil {
		return nil, nil, src, err
	}
	return fset, file, src, nil
}
