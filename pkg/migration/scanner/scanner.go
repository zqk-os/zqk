package scanner

import (
	"errors"
	"io/fs"
	"path/filepath"
	"strings"

	"github.com/zqk-os/zqk/pkg/appledouble"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/strutil"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const emptyValue = ""

// YAMLFile represents a discovered YAML file
type YAMLFile struct {
	Path       string
	ObjectType string // Inferred from directory name (e.g., "backlog" -> "backlog_item")
	ObjectID   string // Extracted from filename or from file (CAS)
	Kind       string // Set from directory (ObjectType) or from file when we read for ID (avoids second read in cache build)
	Size       int64
	ModTime    int64
}

// YAMLScanner scans a directory for YAML files
type YAMLScanner struct {
	rootPath        string
	excludeDirs     []string
	excludePatterns []string
}

// NewYAMLScanner creates a new YAML scanner
// Uses scanner configuration instead of hardcoded exclude lists
func NewYAMLScanner(rootPath string) *YAMLScanner {
	config := GetGlobalScannerConfig()
	if config == nil {
		config = getDefaultScannerConfig()
	}

	cleanRoot := strings.TrimSpace(rootPath)
	if cleanRoot != emptyValue {
		cleanRoot = filepath.Clean(cleanRoot)
	}

	return &YAMLScanner{
		rootPath:        cleanRoot,
		excludeDirs:     config.GetExcludeDirectories("yaml_scanner"),
		excludePatterns: config.GetExcludePatterns("yaml_scanner"),
	}
}

// Scan scans the root directory for YAML files
func (s *YAMLScanner) Scan() ([]*YAMLFile, error) {
	if s == nil {
		return nil, errors.New("yaml scanner is nil")
	}
	if err := strutil.ErrorOnBlank(s.rootPath, "scanner root path cannot be blank"); err != nil {
		return nil, err
	}
	cleanRoot := filepath.Clean(strings.TrimSpace(s.rootPath))
	var files []*YAMLFile

	err := filepath.WalkDir(cleanRoot, func(path string, d fileutil.DirEntry, walkErr error) error {
		file, dirAction, err := s.visitWalkEntry(cleanRoot, path, d, walkErr)
		if err != nil {
			return err
		}
		if dirAction != nil {
			return dirAction
		}
		if file != nil {
			files = append(files, file)
		}
		return nil
	})

	if err != nil {
		return nil, errfmt.Newf("failed to scan directory").Wrap(err)
	}

	return files, nil
}

func (s *YAMLScanner) isExcludedDirName(baseName string) bool {
	for _, excludeDir := range s.excludeDirs {
		if baseName == excludeDir {
			return true
		}
	}
	return false
}

func (s *YAMLScanner) visitWalkEntry(cleanRoot, path string, d fileutil.DirEntry, err error) (*YAMLFile, error, error) {
	if err != nil {
		if fileutil.IsNotExist(err) {
			return nil, nil, nil
		}
		return nil, nil, err
	}

	// Skip symlinks to prevent escaping rootPath
	if d.Type()&fs.ModeSymlink != 0 {
		return nil, nil, nil
	}

	if d.IsDir() {
		if path != cleanRoot && s.isExcludedDirName(filepath.Base(path)) {
			return nil, filepath.SkipDir, nil
		}
		return nil, nil, nil
	}

	if appledouble.SkipPathInTreeWalk(path) {
		return nil, nil, nil
	}

	lowerPath := strings.ToLower(path)
	if !strings.HasSuffix(lowerPath, ".yaml") && !strings.HasSuffix(lowerPath, ".yml") {
		return nil, nil, nil
	}

	relPath, err := filepath.Rel(cleanRoot, path)
	if err != nil {
		return nil, nil, err
	}
	if s.shouldExclude(relPath) {
		return nil, nil, nil
	}

	return s.buildYAMLFile(path, d)
}

func (s *YAMLScanner) buildYAMLFile(path string, d fileutil.DirEntry) (*YAMLFile, error, error) {
	objectType := s.inferObjectType(path)
	objectID := s.extractObjectID(d.Name())
	isHashBasedFile := len(objectID) == 64 && s.isHexString(objectID)

	// Only read file if filename extraction failed, account kind, or CAS hash-based filename.
	objectKind := objectType
	if objectID == emptyValue || objectType == objects.KindAccount || isHashBasedFile {
		fileID, fileKind := s.extractIDAndKindFromFile(path)
		if fileID != emptyValue {
			objectID = fileID
		}
		if fileKind != emptyValue {
			objectKind = fileKind
		}
	}

	info, err := d.Info()
	if err != nil {
		return nil, nil, err
	}

	return &YAMLFile{
		Path:       path,
		ObjectType: objectType,
		ObjectID:   objectID,
		Kind:       objectKind,
		Size:       info.Size(),
		ModTime:    info.ModTime().Unix(),
	}, nil, nil
}

// shouldExclude checks if a file path should be excluded
func (s *YAMLScanner) shouldExclude(relPath string) bool {
	// Check if any part of the path matches exclude directories
	for part := range strings.SplitSeq(relPath, string(filepath.Separator)) {
		for _, excludeDir := range s.excludeDirs {
			if part == excludeDir {
				return true
			}
		}
	}

	// Check exclude patterns
	for _, pattern := range s.excludePatterns {
		matched, err := filepath.Match(pattern, filepath.Base(relPath))
		if err != nil {
			// If pattern is invalid, don't match
			matched = false
		}
		if matched {
			return true
		}
	}

	return false
}

// inferObjectType infers the object type from the directory path
func (s *YAMLScanner) inferObjectType(path string) string {
	dir := filepath.Dir(path)

	current := dir
	var highestMappedKind string

	// Walk up from the file's directory to the rootPath (or filesystem root)
	// The highest directory in the path that maps to a kind defines the object type.
	// This prevents subdirectories (e.g., command_specs/keystore) from incorrectly
	// overriding the parent kind (command_spec) just because their name matches another kind.
	for {
		base := filepath.Base(current)
		objType := objects.GetKindFromDirectory(base)
		if objType != emptyValue {
			highestMappedKind = objType
		}

		if current == s.rootPath || current == "." || current == "/" {
			break
		}

		parent := filepath.Dir(current)
		if parent == current {
			break
		}
		current = parent
	}

	if highestMappedKind != emptyValue {
		return highestMappedKind
	}

	// Default: use immediate directory name if no mapping found anywhere in path
	return filepath.Base(dir)
}

// extractIDAndKindFromFile reads the file once and returns id and kind so cache build does not re-read (avoids 2x I/O).
// Uses fast prefix scan (no full YAML parse) for performance in cache build.
func (s *YAMLScanner) extractIDAndKindFromFile(filePath string) (id, kind string) {
	id, kind = objects.ReadIDAndKindFromYAMLFile(filePath)
	if id != emptyValue {
		return id, kind
	}
	return "", ""
}

// extractObjectID extracts the object ID from the filename
func (s *YAMLScanner) extractObjectID(filename string) string {
	// Remove .yaml/.yml extension case-insensitively
	lower := strings.ToLower(filename)
	switch {
	case strings.HasSuffix(lower, ".yaml"):
		return filename[:len(filename)-len(".yaml")]
	case strings.HasSuffix(lower, ".yml"):
		return filename[:len(filename)-len(".yml")]
	default:
		return filename
	}
}

// isHexString checks if a string contains only hexadecimal characters
func (s *YAMLScanner) isHexString(str string) bool {
	if str == emptyValue {
		return false
	}
	for _, c := range str {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') && (c < 'A' || c > 'F') {
			return false
		}
	}
	return true
}
