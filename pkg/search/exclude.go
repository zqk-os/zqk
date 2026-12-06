package search

import (
	"fmt"
	"path"
	"path/filepath"
	"strings"
)

func normalizeSlashTrimmed(s string) string {
	p := filepath.ToSlash(s)
	for strings.HasPrefix(p, "./") {
		p = strings.TrimPrefix(p, "./")
	}
	p = strings.TrimPrefix(p, "/")
	p = strings.TrimSuffix(p, "/")
	return p
}

// normalizeExcludePattern normalizes a user-supplied glob or path exclude pattern
// into forward-slash form with leading "./" or "/" and trailing "/" trimmed.
func normalizeExcludePattern(raw string) string {
	p := strings.TrimSpace(raw)
	if p == "" {
		return ""
	}
	return normalizeSlashTrimmed(p)
}

// validateGlobPatterns validates all non-empty glob patterns upfront,
// failing closed with a descriptive error if any pattern has malformed glob syntax.
func validateGlobPatterns(kind string, patterns []string) error {
	for _, raw := range patterns {
		norm := normalizeExcludePattern(raw)
		if norm == "" {
			continue
		}
		if _, err := filepath.Match(norm, ""); err != nil {
			return fmt.Errorf("invalid %s glob pattern %q: %w", kind, raw, err)
		}
		if _, err := path.Match(norm, ""); err != nil {
			return fmt.Errorf("invalid %s glob pattern %q: %w", kind, raw, err)
		}
	}
	return nil
}

// validateExcludePatterns validates all non-empty exclude glob patterns upfront,
// failing closed with a descriptive error if any pattern has malformed glob syntax.
func validateExcludePatterns(patterns []string) error {
	return validateGlobPatterns("exclude", patterns)
}

// validateIncludePatterns validates all non-empty include glob patterns upfront,
// failing closed with a descriptive error if any pattern has malformed glob syntax.
func validateIncludePatterns(patterns []string) error {
	return validateGlobPatterns("include", patterns)
}

// matchesIncludePattern reports whether relPath matches any of the supplied include patterns.
// When patterns is empty, all files are included.
func matchesIncludePattern(relPath string, patterns []string) bool {
	if len(patterns) == 0 {
		return true
	}
	return matchesExcludePattern(relPath, patterns)
}

// matchesExcludePattern reports whether relPath matches any of the supplied exclude patterns.
// Paths and patterns are normalized with filepath.ToSlash. A pattern matches if it matches:
//   - the file basename (e.g. "*_test.go" at any nesting depth),
//   - the full relative path (e.g. "docs/*.md", "pkg/foo/*"),
//   - any individual path segment (e.g. "testdata" excludes "pkg/foo/testdata/bar.go"), or
//   - a directory prefix / trailing "/*" or "/**" subtree prefix.
func matchesExcludePattern(relPath string, patterns []string) bool {
	if len(patterns) == 0 {
		return false
	}
	normPath := normalizeExcludePath(relPath)
	if normPath == "" || normPath == "." {
		return false
	}

	base := path.Base(normPath)
	segments := strings.Split(normPath, "/")
	ancestors := collectAncestorPrefixes(segments)

	for _, raw := range patterns {
		normPat := normalizeExcludePattern(raw)
		if normPat == "" {
			continue
		}
		if matchesSingleExcludePattern(normPath, base, segments, ancestors, normPat) {
			return true
		}
	}
	return false
}

func normalizeExcludePath(relPath string) string {
	return normalizeSlashTrimmed(filepath.Clean(relPath))
}

func collectAncestorPrefixes(segments []string) []string {
	if len(segments) <= 1 {
		return nil
	}
	ancestors := make([]string, 0, len(segments)-1)
	var b strings.Builder
	for i := 0; i < len(segments)-1; i++ {
		if i > 0 {
			b.WriteByte('/')
		}
		b.WriteString(segments[i])
		ancestors = append(ancestors, b.String())
	}
	return ancestors
}

func matchesSingleExcludePattern(normPath, base string, segments, ancestors []string, normPat string) bool {
	if dirPrefix, ok := trimSubtreeGlobSuffix(normPat); ok && dirPrefix != "" {
		if matchesPathOrAncestor(normPath, ancestors, dirPrefix) {
			return true
		}
	}

	if ok, err := path.Match(normPat, normPath); err == nil && ok {
		return true
	}

	for _, anc := range ancestors {
		if ok, err := path.Match(normPat, anc); err == nil && ok {
			return true
		}
	}

	if !strings.Contains(normPat, "/") {
		if ok, err := path.Match(normPat, base); err == nil && ok {
			return true
		}
		for _, seg := range segments {
			if ok, err := path.Match(normPat, seg); err == nil && ok {
				return true
			}
		}
	}

	return false
}

func trimSubtreeGlobSuffix(normPat string) (string, bool) {
	if strings.HasSuffix(normPat, "/**") {
		return strings.TrimSuffix(normPat, "/**"), true
	}
	if strings.HasSuffix(normPat, "/*") {
		return strings.TrimSuffix(normPat, "/*"), true
	}
	return "", false
}

func matchesPathOrAncestor(normPath string, ancestors []string, dirPrefix string) bool {
	if normPath == dirPrefix || strings.HasPrefix(normPath, dirPrefix+"/") {
		return true
	}
	if ok, err := path.Match(dirPrefix, normPath); err == nil && ok {
		return true
	}
	for _, anc := range ancestors {
		if ok, err := path.Match(dirPrefix, anc); err == nil && ok {
			return true
		}
	}
	return false
}
