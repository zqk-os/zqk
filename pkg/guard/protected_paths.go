// Package guard implements protected-path write grants, change attestation,
// disparity requests, and cryptographically signed overrides (Issue #2768).
package guard

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"path"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/execwrap"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	// GuardDirName is the subdirectory under .zqk/ storing grants, attestations, disparities, and nonces.
	GuardDirName = "guard"

	// AbsentFileHash is the sentinel base hash recorded when a granted path does not exist yet.
	AbsentFileHash = "ABSENT"

	emptyValue = ""
)

// ProtectedPathsConfigRelPath returns the repo-relative path to the protected-paths config file.
func ProtectedPathsConfigRelPath() string {
	return path.Join(paths.ProjectDataDir, "config", "protected_paths.yaml")
}

// ProtectedPathsConfig is the on-disk YAML representation of the project-level protected-path set.
type ProtectedPathsConfig struct {
	Version int      `yaml:"version" json:"version"`
	Paths   []string `yaml:"paths" json:"paths"`
}

// DefaultProtectedPaths returns the default protected host steering files, hook directories,
// and skill directories that agents may not edit without an explicit signed write grant.
func DefaultProtectedPaths() []string {
	dataDir := paths.ProjectDataDir
	return []string{
		"AGENTS.md",
		".agents/*",
		".agents/**",
		"CLAUDE.md",
		".claude/*",
		".claude/**",
		".cursor/hooks*",
		".cursor/hooks/**",
		".cursor/skills*",
		".cursor/skills/**",
		".cursor/rules*",
		".cursor/rules/**",
		path.Join(dataDir, "hooks*"),
		path.Join(dataDir, "hooks", "**"),
		path.Join(dataDir, "skills*"),
		path.Join(dataDir, "skills", "**"),
		ProtectedPathsConfigRelPath(),
		ApproversConfigRelPath(),
		path.Join(dataDir, "keystore", "*"),
		path.Join(dataDir, "keystore", "**"),
		".iderules",
		".ide/**",
		".clinerules",
		".cline/**",
		".roorules",
		".roo/**",
		".rules",
		".zed/**",
		".continuerules",
		".continue/**",
		".aider.conf.yml",
		"CONVENTIONS.md",
		".windsurfrules",
		".windsurf/**",
		"GEMINI.md",
		".gemini/**",
		"ANTIGRAVITY.md",
		".agent/**",
		"OPENCLAW.md",
		".openclaw/**",
		".mcp.json",
	}
}

// ProtectedPathsConfigPath returns the absolute path to <projectRoot>/<dataDir>/config/protected_paths.yaml.
func ProtectedPathsConfigPath(projectRoot string) string {
	return filepath.Join(projectRoot, filepath.FromSlash(ProtectedPathsConfigRelPath()))
}

// GuardDir returns the absolute path to <projectRoot>/.zqk/guard.
func GuardDir(projectRoot string) string {
	return filepath.Join(projectRoot, paths.ProjectDataDir, GuardDirName)
}

// LoadProtectedPaths loads the project's protected-path patterns.
// Fail-closed: if the config file exists but cannot be read or parsed, or if the
// project root is empty, it returns an error so callers deny protected writes.
// If the config file does not exist yet, it returns DefaultProtectedPaths().
func LoadProtectedPaths(projectRoot string) ([]string, error) {
	if strings.TrimSpace(projectRoot) == emptyValue {
		return nil, errfmt.Errorf("protected paths: project root is required")
	}
	cfgPath := ProtectedPathsConfigPath(projectRoot)
	data, err := fileutil.ReadFile(cfgPath)
	if err != nil {
		if fileutil.IsNotExist(err) {
			return DefaultProtectedPaths(), nil
		}
		return nil, errfmt.Newf("protected paths: failed to read %s", cfgPath).Wrap(err)
	}
	return parseProtectedPathsYAML(data, cfgPath)
}

// SaveProtectedPaths persists the protected-path set to .zqk/config/protected_paths.yaml.
func SaveProtectedPaths(projectRoot string, patterns []string) error {
	if strings.TrimSpace(projectRoot) == emptyValue {
		return errfmt.Errorf("protected paths: project root is required")
	}
	cfgPath := ProtectedPathsConfigPath(projectRoot)
	if err := fileutil.MkdirAll(filepath.Dir(cfgPath), paths.DirPerm755); err != nil {
		return errfmt.Newf("protected paths: create config dir").Wrap(err)
	}
	cfg := ProtectedPathsConfig{
		Version: 1,
		Paths:   patterns,
	}
	data, err := yaml.Marshal(&cfg)
	if err != nil {
		return errfmt.Newf("protected paths: marshal config").Wrap(err)
	}
	return fileutil.WriteFileAtomic(cfgPath, data, paths.FilePerm644)
}

// LoadProtectedPathsFromGitRef reads the protected-path set from a trusted git ref
// (e.g., origin/main) via `git show <ref>:.zqk/config/protected_paths.yaml`.
// If the file is not present at that ref, it falls back to DefaultProtectedPaths().
// If git fails for any other reason or the YAML is malformed, it fails closed.
func LoadProtectedPathsFromGitRef(ctx context.Context, projectRoot, gitRef string) ([]string, error) {
	if strings.TrimSpace(projectRoot) == emptyValue {
		return nil, errfmt.Errorf("protected paths: project root is required")
	}
	ref := strings.TrimSpace(gitRef)
	if ref == emptyValue {
		return LoadProtectedPaths(projectRoot)
	}
	// Verify the git ref itself exists before checking the config file at that ref.
	verifyCmd := execwrap.CommandContext(ctx, "git", "-C", projectRoot, "rev-parse", "--verify", "--quiet", ref+"^{commit}")
	if out, err := verifyCmd.CombinedOutput(); err != nil {
		return nil, errfmt.Errorf("protected paths: invalid git ref %q: %s", ref, strings.TrimSpace(string(out)))
	}

	cfgRel := ProtectedPathsConfigRelPath()
	spec := ref + ":" + cfgRel
	showCmd := execwrap.CommandContext(ctx, "git", "-C", projectRoot, "show", spec)
	data, err := showCmd.CombinedOutput()
	if err != nil {
		msg := string(data)
		if strings.Contains(msg, "does not exist") || strings.Contains(msg, "exists on disk, but not in") || strings.Contains(msg, "Path '"+cfgRel+"' does not exist") {
			return DefaultProtectedPaths(), nil
		}
		return nil, errfmt.Errorf("protected paths: git show %s failed: %s", spec, strings.TrimSpace(msg))
	}
	return parseProtectedPathsYAML(data, spec)
}

func parseProtectedPathsYAML(data []byte, source string) ([]string, error) {
	if len(strings.TrimSpace(string(data))) == 0 {
		return nil, errfmt.Errorf("protected paths: %s is empty (fail-closed)", source)
	}
	var cfg ProtectedPathsConfig
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return nil, errfmt.Newf("protected paths: parse %s", source).Wrap(err)
	}
	if len(cfg.Paths) == 0 {
		return nil, errfmt.Errorf("protected paths: %s declares no paths (fail-closed)", source)
	}
	cleaned := make([]string, 0, len(cfg.Paths))
	for _, p := range cfg.Paths {
		norm := NormalizeRelPath(p)
		if norm != emptyValue {
			cleaned = append(cleaned, norm)
		}
	}
	if len(cleaned) == 0 {
		return nil, errfmt.Errorf("protected paths: %s contains no valid paths (fail-closed)", source)
	}
	return cleaned, nil
}

// NormalizeRelPath converts a file path to a clean forward-slash repo-relative path.
func NormalizeRelPath(p string) string {
	trimmed := strings.TrimSpace(p)
	if trimmed == emptyValue {
		return emptyValue
	}
	slashed := filepath.ToSlash(trimmed)
	cleaned := path.Clean(slashed)
	cleaned = strings.TrimPrefix(cleaned, "./")
	if cleaned == "." {
		return emptyValue
	}
	return cleaned
}

// MatchProtectedPath reports whether relPath matches any pattern in patterns.
// Supports exact paths, single-segment globs (*), and recursive globs (**).
// Matching is case-insensitive to protect case-insensitive filesystems (e.g. macOS APFS).
func MatchProtectedPath(relPath string, patterns []string) (bool, string) {
	normPath := strings.ToLower(NormalizeRelPath(relPath))
	if normPath == emptyValue {
		return false, emptyValue
	}
	for _, rawPattern := range patterns {
		pat := strings.ToLower(NormalizeRelPath(rawPattern))
		if pat == emptyValue {
			continue
		}
		if matchGlob(pat, normPath) {
			return true, rawPattern
		}
	}
	return false, emptyValue
}

// matchGlob matches a normalized slash-separated path against a pattern supporting * and **.
func matchGlob(pattern, target string) bool {
	if pattern == target {
		return true
	}
	if strings.HasSuffix(pattern, "/**") {
		prefix := strings.TrimSuffix(pattern, "/**")
		if target == prefix || strings.HasPrefix(target, prefix+"/") {
			return true
		}
	}
	if strings.Contains(pattern, "**") {
		patParts := strings.Split(pattern, "/")
		tgtParts := strings.Split(target, "/")
		return matchSegments(patParts, tgtParts)
	}
	matched, err := path.Match(pattern, target)
	if err == nil && matched {
		return true
	}
	// Also support prefix glob like ".cursor/hooks*" matching ".cursor/hooks/foo.sh"
	if strings.HasSuffix(pattern, "*") && !strings.Contains(strings.TrimSuffix(pattern, "*"), "*") {
		prefix := strings.TrimSuffix(pattern, "*")
		if strings.HasPrefix(target, prefix) {
			return true
		}
	}
	return false
}

func matchSegments(patParts, tgtParts []string) bool {
	if len(patParts) == 0 {
		return len(tgtParts) == 0
	}
	if patParts[0] == "**" {
		if matchSegments(patParts[1:], tgtParts) {
			return true
		}
		if len(tgtParts) > 0 {
			return matchSegments(patParts, tgtParts[1:])
		}
		return false
	}
	if len(tgtParts) == 0 {
		return false
	}
	matched, err := path.Match(patParts[0], tgtParts[0])
	if err != nil || !matched {
		return false
	}
	return matchSegments(patParts[1:], tgtParts[1:])
}

// FileSHA256 computes the hex SHA-256 hash of a file on disk, or AbsentFileHash if it does not exist.
func FileSHA256(absPath string) (string, error) {
	data, err := fileutil.ReadFile(absPath)
	if err != nil {
		if fileutil.IsNotExist(err) {
			return AbsentFileHash, nil
		}
		return emptyValue, errfmt.Newf("hash file %s", absPath).Wrap(err)
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}
