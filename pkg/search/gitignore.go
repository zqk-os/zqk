package search

import (
	"path"
	"path/filepath"
	"strings"

	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const gitIgnoreFilename = ".gitignore"

type gitIgnoreRule struct {
	baseDir  string // slash-separated relative dir where the .gitignore lives ("" for root)
	pattern  string
	negated  bool
	dirOnly  bool
	anchored bool // pattern had a leading '/' or contained '/' (matches relative to baseDir)
}

type gitIgnoreMatcher struct {
	rules []gitIgnoreRule
}

// loadGitIgnoreForRoot loads .gitignore rules from root (and any parent directories up to the
// nearest .git boundary if root is inside a git repository).
func loadGitIgnoreForRoot(root string) *gitIgnoreMatcher {
	m := &gitIgnoreMatcher{}
	cleanRoot := filepath.Clean(root)

	// Walk up to find a .git boundary; if root is not inside a git repo, only inspect root itself.
	var ancestors []string
	cur := cleanRoot
	foundGit := false
	for {
		ancestors = append(ancestors, cur)
		if fileutil.Exists(filepath.Join(cur, ".git")) {
			foundGit = true
			break
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		cur = parent
	}
	if !foundGit {
		ancestors = ancestors[:1]
	}

	// Apply outermost ancestor .gitignore first so inner rules override outer ones.
	for i := len(ancestors) - 1; i >= 0; i-- {
		dir := ancestors[i]
		ignorePath := filepath.Join(dir, gitIgnoreFilename)
		if !fileutil.Exists(ignorePath) {
			continue
		}
		data, err := fileutil.ReadFile(ignorePath)
		if err != nil {
			continue
		}
		m.addRules("", string(data))
	}
	return m
}

// hasRules reports whether any .gitignore rules are currently loaded.
func (m *gitIgnoreMatcher) hasRules() bool {
	return m != nil && len(m.rules) > 0
}

// loadNestedGitIgnore loads a .gitignore file located in a walked subdirectory relDir (slash-separated).
func (m *gitIgnoreMatcher) loadNestedGitIgnore(absDir, relDir string) {
	if m == nil {
		return
	}
	ignorePath := filepath.Join(absDir, gitIgnoreFilename)
	if !fileutil.Exists(ignorePath) {
		return
	}
	data, err := fileutil.ReadFile(ignorePath)
	if err != nil {
		return
	}
	m.addRules(filepath.ToSlash(relDir), string(data))
}

func (m *gitIgnoreMatcher) addRules(baseDir, content string) {
	baseDir = strings.Trim(baseDir, "/")
	for _, rawLine := range strings.Split(content, "\n") {
		line := strings.TrimRight(rawLine, "\r")
		if strings.TrimSpace(line) == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}

		rule := gitIgnoreRule{baseDir: baseDir}
		if strings.HasPrefix(line, "!") {
			rule.negated = true
			line = strings.TrimPrefix(line, "!")
			if line == "" {
				continue
			}
		}
		if strings.HasSuffix(line, "/") {
			rule.dirOnly = true
			line = strings.TrimSuffix(line, "/")
			if line == "" {
				continue
			}
		}
		if strings.HasPrefix(line, "/") {
			rule.anchored = true
			line = strings.TrimPrefix(line, "/")
		} else if strings.Contains(line, "/") {
			rule.anchored = true
		}
		if line == "" {
			continue
		}
		rule.pattern = line
		m.rules = append(m.rules, rule)
	}
}

// IsIgnored reports whether relPath (relative to walk root) is ignored according to loaded .gitignore rules.
func (m *gitIgnoreMatcher) IsIgnored(relPath string, isDir bool) bool {
	if m == nil || len(m.rules) == 0 {
		return false
	}
	rel := strings.TrimPrefix(filepath.ToSlash(relPath), "./")
	rel = strings.Trim(rel, "/")
	if rel == "" || rel == "." {
		return false
	}

	ignored := false
	for _, rule := range m.rules {
		if rule.dirOnly && !isDir {
			// A directory-only rule like "secrets/" also ignores files inside secrets/
			// when checked directly, though WalkDir skips the directory itself.
			if !rule.matchesAsAncestorDir(rel) {
				continue
			}
			ignored = !rule.negated
			continue
		}
		if rule.matches(rel) {
			ignored = !rule.negated
		}
	}
	return ignored
}

func (r gitIgnoreRule) relToBase(rel string) (string, bool) {
	if r.baseDir == "" {
		return rel, true
	}
	prefix := r.baseDir + "/"
	if !strings.HasPrefix(rel, prefix) {
		return "", false
	}
	return strings.TrimPrefix(rel, prefix), true
}

func (r gitIgnoreRule) matches(rel string) bool {
	sub, ok := r.relToBase(rel)
	if !ok || sub == "" {
		return false
	}
	if !r.anchored {
		base := path.Base(sub)
		if matchGitIgnoreGlob(r.pattern, base) {
			return true
		}
	}
	return matchGitIgnoreGlob(r.pattern, sub)
}

func (r gitIgnoreRule) matchesAsAncestorDir(rel string) bool {
	sub, ok := r.relToBase(rel)
	if !ok || sub == "" {
		return false
	}
	parts := strings.Split(sub, "/")
	for i := 0; i < len(parts)-1; i++ {
		prefix := strings.Join(parts[:i+1], "/")
		if !r.anchored && matchGitIgnoreGlob(r.pattern, parts[i]) {
			return true
		}
		if matchGitIgnoreGlob(r.pattern, prefix) {
			return true
		}
	}
	return false
}

// matchGitIgnoreGlob matches a slash-separated pattern (supporting ** wildcards) against target.
func matchGitIgnoreGlob(pattern, target string) bool {
	if !strings.Contains(pattern, "**") {
		matched, err := path.Match(pattern, target)
		return err == nil && matched
	}
	return matchDoublestar(strings.Split(pattern, "/"), strings.Split(target, "/"))
}

func matchDoublestar(patParts, targetParts []string) bool {
	if len(patParts) == 0 {
		return len(targetParts) == 0
	}
	if patParts[0] == "**" {
		// ** matches zero or more path segments.
		if matchDoublestar(patParts[1:], targetParts) {
			return true
		}
		if len(targetParts) > 0 {
			return matchDoublestar(patParts, targetParts[1:])
		}
		return false
	}
	if len(targetParts) == 0 {
		return false
	}
	matched, err := path.Match(patParts[0], targetParts[0])
	if err != nil || !matched {
		return false
	}
	return matchDoublestar(patParts[1:], targetParts[1:])
}
