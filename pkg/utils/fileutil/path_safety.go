package fileutil

import (
	"path/filepath"
	"strings"

	"github.com/zqk-os/zqk/pkg/errfmt"
)

var (
	// ErrUnsafeFlagPath is returned when a path or path segment begins with a hyphen ('-').
	ErrUnsafeFlagPath = errfmt.Errorf("unsafe path: flag-like segment prohibited")
)

// ValidateSafePath verifies that a path does not begin with a flag-like prefix ('-')
// and does not contain double-hyphen flag segments ('--...'). Intermediate directory
// names starting with a single hyphen (such as macOS/Claude Code scratch paths like
// /private/tmp/claude-501/-Users-alice/x.yaml) are permitted.
func ValidateSafePath(path string) error {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return nil
	}
	clean := filepath.Clean(trimmed)
	if strings.Contains(clean, "\x00") {
		return errfmt.Errorf("%w: null byte prohibited", ErrUnsafeFlagPath)
	}
	if strings.HasPrefix(trimmed, "-") || strings.HasPrefix(clean, "-") {
		return errfmt.Errorf("%w: path %q begins with flag-like prefix", ErrUnsafeFlagPath, path)
	}

	parts := strings.Split(clean, string(filepath.Separator))
	for _, part := range parts {
		if part == "." || part == ".." || part == "" {
			continue
		}
		if strings.HasPrefix(part, "--") {
			return errfmt.Errorf("%w: path %q contains flag-like segment %q", ErrUnsafeFlagPath, path, part)
		}
	}
	return nil
}

// ResolveExistingSymlinkPath cleans p, makes it absolute, and resolves symlinks when possible.
// done is true when the result is final: an empty input returns an empty result, and an
// existing path returns its symlink-resolved form. When done is false, cleaned is the
// absolute cleaned path whose missing suffix still needs ancestor resolution.
func ResolveExistingSymlinkPath(p string) (cleaned, resolved string, done bool) {
	cleaned = filepath.Clean(strings.TrimSpace(p))
	if cleaned == "" || cleaned == "." {
		return cleaned, "", true
	}
	if abs, err := filepath.Abs(cleaned); err == nil {
		cleaned = abs
	}
	if target, err := filepath.EvalSymlinks(cleaned); err == nil {
		return cleaned, filepath.Clean(target), true
	}
	return cleaned, "", false
}
