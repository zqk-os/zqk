package search

import (
	"bytes"
	"io"
	"io/fs"
	"path/filepath"
	"strings"

	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// DefaultIgnoreDirs contains directory names excluded from search by default.
var DefaultIgnoreDirs = map[string]bool{
	".git":           true,
	".gemini":        true,
	"vendor":         true,
	"node_modules":   true,
	"bin":            true,
	"dist":           true,
	"dist-community": true,
	"build":          true,
	"target":         true,
	".vscode":        true,
	".idea":          true,
	"tmp":            true,
	".cache":         true,
	".cursor":        true,
	".claude":        true,
}

func init() {
	DefaultIgnoreDirs[paths.DefaultProjectStateDir] = true
}

// ZqkIgnoredSubdirs contains subdirectories under .zqk that should always be ignored (runtime caches/logs/builds).
var ZqkIgnoredSubdirs = map[string]bool{
	"cache":                 true,
	"state":                 true,
	"logs":                  true,
	"wal":                   true,
	"lock":                  true,
	"autofix":               true,
	objects.FieldKeyMetrics: true,
	"cleanup":               true,
	"test-bundles":          true,
	"keystore":              true,
	"credentials":           true,
	"streams":               true,
	"pre-commit":            true,
	"system-health":         true,
}

// DefaultIgnoreExtensions contains binary and noise extensions excluded by default when no explicit extension filter is passed.
var DefaultIgnoreExtensions = map[string]bool{
	".exe": true, ".dll": true, ".so": true, ".dylib": true, ".bin": true,
	".test": true, ".out": true, ".o": true, ".a": true,
	".tar": true, ".gz": true, ".tgz": true, ".zip": true, ".bz2": true, ".xz": true, ".7z": true,
	".png": true, ".jpg": true, ".jpeg": true, ".gif": true, ".ico": true, ".webp": true, ".bmp": true,
	".pdf": true, ".woff": true, ".woff2": true, ".ttf": true, ".eot": true,
	".csnap": true, ".db": true, ".sqlite": true,
	".hashes": true, ".index": true,
	".log": true, ".tmp": true, ".bak": true, ".swp": true,
}

// IsBinary detects whether content contains null bytes in the first 512 bytes,
// indicating binary content (same heuristic used by git and file).
func IsBinary(data []byte) bool {
	checkLen := len(data)
	if checkLen > 512 {
		checkLen = 512
	}
	return bytes.IndexByte(data[:checkLen], 0) != -1
}

// IsBinaryFile inspects the first 512 bytes of a file to check for binary content.
// Non-regular files (FIFOs, sockets, device nodes) are rejected before open so
// readers never block on named pipes.
func IsBinaryFile(path string) bool {
	info, err := fileutil.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return true // Treat missing, unreadable, or non-regular files as skipped
	}
	f, err := fileutil.Open(path)
	if err != nil {
		return true // Treat unreadable files as skipped/binary
	}
	defer f.Close()

	buf := make([]byte, 512)
	n, err := f.Read(buf)
	if err != nil && err != io.EOF {
		return true
	}
	return IsBinary(buf[:n])
}

// MatchExtension checks if a path matches the desired file extensions.
func MatchExtension(path string, exts []string) bool {
	ext := strings.ToLower(filepath.Ext(path))
	if len(exts) == 0 {
		return !DefaultIgnoreExtensions[ext]
	}
	for _, target := range exts {
		target = strings.ToLower(target)
		if !strings.HasPrefix(target, ".") {
			target = "." + target
		}
		if ext == target {
			return true
		}
	}
	return false
}

// ShouldSkipDir returns true if a directory should be skipped during walk.
func ShouldSkipDir(name string, includeHidden bool, customExcludes []string) bool {
	if name == ".git" {
		return true
	}
	// Always skip heavy build / vendor dirs
	if name == "vendor" || name == "node_modules" || name == "dist" || name == "dist-community" || name == "bin" || name == "target" || name == paths.DefaultProjectStateDir {
		return true
	}
	if ZqkIgnoredSubdirs[name] {
		return true
	}
	if !includeHidden {
		if strings.HasPrefix(name, ".") && name != "." && name != ".." {
			// Whitelist .agent, .agents, and .zqk for core project knowledge
			if name != ".agent" && name != ".agents" && name != paths.ProjectDataDir {
				return true
			}
		}
		if DefaultIgnoreDirs[name] {
			return true
		}
	}
	for _, exclude := range customExcludes {
		if strings.EqualFold(name, exclude) {
			return true
		}
	}
	return false
}

const (
	// maxCollectedFileBytes caps per-file size (2 MiB) to prevent memory exhaustion and I/O stalls.
	maxCollectedFileBytes = 2 * 1024 * 1024
	// execFilePermMask identifies executable permission bits on extensionless binaries.
	execFilePermMask = 0o111
)

// collectedFile pairs a collected file path with its lightweight filesystem metadata.
type collectedFile struct {
	path string
	meta IndexedFileMeta
}

// CollectFiles gathers candidate file paths under root that pass extension and directory filters.
func CollectFiles(root string, opts SearchOptions) ([]string, error) {
	collected, err := collectFilesWithMeta(root, opts)
	if err != nil {
		return nil, err
	}
	if len(collected) == 0 {
		return nil, nil
	}
	files := make([]string, len(collected))
	for i, cf := range collected {
		files[i] = cf.path
	}
	return files, nil
}

func shouldSkipDirForOptions(name, relDir string, opts SearchOptions) bool {
	if len(opts.ExcludePatterns) > 0 && matchesExcludePattern(relDir, opts.ExcludePatterns) {
		return true
	}
	if name == "vendor" && opts.IncludeVendor {
		for _, exclude := range opts.ExcludePatterns {
			if strings.EqualFold(name, exclude) {
				return true
			}
		}
		return false
	}
	return ShouldSkipDir(name, opts.IncludeHidden, opts.ExcludePatterns)
}

// collectFilesWithMeta walks root using the canonical ignore and symlink rules
// (never following symlinks) and returns each candidate file alongside its mtime/size metadata.
func collectFilesWithMeta(root string, opts SearchOptions) ([]collectedFile, error) {
	if err := validateExcludePatterns(opts.ExcludePatterns); err != nil {
		return nil, err
	}
	if err := validateIncludePatterns(opts.IncludePatterns); err != nil {
		return nil, err
	}

	root = filepath.Clean(root)
	info, err := fileutil.Stat(root)
	if err != nil {
		return nil, err
	}

	if !info.IsDir() {
		return collectSingleFileWithMeta(root, info, opts), nil
	}

	var gitIgnore *gitIgnoreMatcher
	if !opts.NoIgnore {
		gitIgnore = loadGitIgnoreForRoot(root)
	}

	var files []collectedFile
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		return walkCollectFileEntry(root, path, d, err, opts, gitIgnore, &files)
	})
	if err != nil {
		return nil, err
	}
	return files, nil
}

func collectSingleFileWithMeta(root string, info fs.FileInfo, opts SearchOptions) []collectedFile {
	if !info.Mode().IsRegular() {
		return nil
	}
	if !matchesIncludePattern(root, opts.IncludePatterns) {
		return nil
	}
	if matchesExcludePattern(root, opts.ExcludePatterns) {
		return nil
	}
	if !MatchExtension(root, opts.FileExtensions) {
		return nil
	}
	if IsBinaryFile(root) {
		return nil
	}
	return []collectedFile{
		{
			path: root,
			meta: IndexedFileMeta{
				ModTimeUnixNano: info.ModTime().UnixNano(),
				Size:            info.Size(),
			},
		},
	}
}

func walkCollectFileEntry(
	root, path string,
	d fs.DirEntry,
	err error,
	opts SearchOptions,
	gitIgnore *gitIgnoreMatcher,
	files *[]collectedFile,
) error {
	if err != nil {
		logging.LogSwallowedError(err)
		return nil // Skip unreadable paths without terminating walk
	}

	if d.IsDir() {
		if path == root {
			return nil
		}
		relDir, relErr := filepath.Rel(root, path)
		if relErr != nil {
			relDir = d.Name()
		}
		if shouldSkipDirForOptions(d.Name(), relDir, opts) {
			return filepath.SkipDir
		}
		if gitIgnore.hasRules() && gitIgnore.IsIgnored(relDir, true) {
			return filepath.SkipDir
		}
		if gitIgnore != nil {
			gitIgnore.loadNestedGitIgnore(path, relDir)
		}
		return nil
	}

	if !d.Type().IsRegular() {
		return nil
	}

	name := d.Name()
	if !opts.IncludeHidden && strings.HasPrefix(name, ".") {
		return nil
	}

	if !matchesWalkerFileFilters(root, path, opts, gitIgnore) {
		return nil
	}
	if isSkippedInternalSearchArtifact(name) || !MatchExtension(path, opts.FileExtensions) {
		return nil
	}

	entryInfo, statErr := d.Info()
	if statErr != nil {
		logging.LogSwallowedError(statErr)
		return nil
	}
	// Skip oversized files (>2MB) to prevent memory exhaustion and I/O stalls
	if entryInfo.Size() > maxCollectedFileBytes {
		return nil
	}
	// Skip executable files with no extension (compiled Mach-O/ELF binaries)
	if filepath.Ext(name) == "" && entryInfo.Mode()&execFilePermMask != 0 {
		return nil
	}

	*files = append(*files, collectedFile{
		path: path,
		meta: IndexedFileMeta{
			ModTimeUnixNano: entryInfo.ModTime().UnixNano(),
			Size:            entryInfo.Size(),
		},
	})
	return nil
}

func matchesWalkerFileFilters(root, path string, opts SearchOptions, gitIgnore *gitIgnoreMatcher) bool {
	if !gitIgnore.hasRules() && len(opts.ExcludePatterns) == 0 && len(opts.IncludePatterns) == 0 {
		return true
	}
	relPath, relErr := filepath.Rel(root, path)
	if relErr != nil {
		relPath = path
	}
	if gitIgnore.hasRules() && gitIgnore.IsIgnored(relPath, false) {
		return false
	}
	if len(opts.IncludePatterns) > 0 && !matchesIncludePattern(relPath, opts.IncludePatterns) {
		return false
	}
	if len(opts.ExcludePatterns) > 0 && matchesExcludePattern(relPath, opts.ExcludePatterns) {
		return false
	}
	return true
}

func isSkippedInternalSearchArtifact(name string) bool {
	if strings.HasSuffix(name, "_cache.json") || strings.HasSuffix(name, ".cache.json") || strings.HasSuffix(name, ".idx") {
		return true
	}
	// Skip known root/intermediate compiled binaries with no extension
	return name == "zqk" || name == "zqk-mcp" || name == "zqk_local" || name == "split-pri-214-by-theme" || name == "seed_brand_assets_to_glossary"
}
