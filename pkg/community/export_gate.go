package community

import (
	"bytes"
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"

	"github.com/zqk-os/zqk/pkg/git"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// Violation represents a prohibited path or content discovered in the community tree.
type Violation struct {
	Path    string `json:"path"`
	Rule    string `json:"rule"`
	Message string `json:"message"`
}

// ExportGateResult encapsulates the audit findings of the open-core export gate (BLI-SCRIPT-PROD-RELEASE-003).
type ExportGateResult struct {
	TargetDirectory string      `json:"target_directory"`
	FilesAudited    int         `json:"files_audited"`
	Violations      []Violation `json:"violations"`
	Passed          bool        `json:"passed"`
}

// DefaultProhibitedPatterns lists substrings and paths strictly forbidden from the open community distribution.
var DefaultProhibitedPatterns = []string{
	"scripts/zqk-internal",
	".gemini",
	".cursor",
	"brain",
	".env.local",
	"private_key",
	"id_rsa",
	"id_ed25519",
}

// DefaultProhibitedExtensions lists file extensions forbidden from public release packages.
var DefaultProhibitedExtensions = []string{
	".pem",
	".key",
	".csnap.bak",
}

func getGitIgnoredPaths(targetDir string) map[string]bool {
	ignored := make(map[string]bool)
	g := git.NewFacade(targetDir)
	out, err := g.StatusIgnoredPorcelain()
	if err != nil {
		return ignored
	}
	lines := bytes.Split(out, []byte("\n"))
	for _, line := range lines {
		if bytes.HasPrefix(line, []byte("!! ")) {
			p := strings.TrimSpace(string(line[3:]))
			p = strings.TrimSuffix(p, "/")
			p = filepath.ToSlash(p)
			if p != "" {
				ignored[p] = true
			}
		}
	}
	return ignored
}

// RunExportGate audits targetDir recursively against open-core distribution policies.
func RunExportGate(targetDir string, extraProhibited []string) (*ExportGateResult, error) {
	absDir, err := resolveExportGateDir(targetDir)
	if err != nil {
		return nil, err
	}

	prohibited := append([]string{}, DefaultProhibitedPatterns...)
	prohibited = append(prohibited, extraProhibited...)
	ignoredPaths := getGitIgnoredPaths(absDir)

	result := &ExportGateResult{
		TargetDirectory: absDir,
		Violations:      make([]Violation, 0),
		Passed:          true,
	}

	err = filepath.WalkDir(absDir, func(path string, d fs.DirEntry, walkErr error) error {
		return auditExportGateEntry(absDir, path, d, walkErr, ignoredPaths, prohibited, result)
	})
	if err != nil {
		return nil, fmt.Errorf("error walking target tree: %w", err)
	}

	if len(result.Violations) > 0 {
		result.Passed = false
	}

	return result, nil
}

func resolveExportGateDir(targetDir string) (string, error) {
	if targetDir == "" {
		targetDir = "."
	}
	absDir, err := filepath.Abs(targetDir)
	if err != nil {
		return "", fmt.Errorf("failed to resolve target directory: %w", err)
	}
	info, err := fileutil.Stat(absDir)
	if err != nil {
		return "", fmt.Errorf("target directory does not exist: %w", err)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("target path is not a directory: %s", absDir)
	}
	return absDir, nil
}

func auditExportGateEntry(
	absDir, path string,
	d fs.DirEntry,
	walkErr error,
	ignoredPaths map[string]bool,
	prohibited []string,
	result *ExportGateResult,
) error {
	if walkErr != nil {
		return walkErr
	}

	rel, relErr := filepath.Rel(absDir, path)
	if relErr != nil {
		return relErr
	}
	if rel == "." {
		return nil
	}

	normRel := filepath.ToSlash(rel)
	if isExportPathIgnored(normRel, ignoredPaths) {
		if d.IsDir() {
			return filepath.SkipDir
		}
		return nil
	}

	if d.IsDir() && isSkippedExportDir(d.Name()) {
		return filepath.SkipDir
	}

	if v, matched := findProhibitedPathViolation(normRel, prohibited); matched {
		result.Violations = append(result.Violations, v)
		if d.IsDir() {
			return filepath.SkipDir
		}
	}

	if !d.IsDir() {
		result.FilesAudited++
		if v, matched := findProhibitedExtensionViolation(normRel, d.Name()); matched {
			result.Violations = append(result.Violations, v)
		}
	}
	return nil
}

func isExportPathIgnored(normRel string, ignoredPaths map[string]bool) bool {
	if ignoredPaths[normRel] {
		return true
	}
	for ign := range ignoredPaths {
		if strings.HasPrefix(normRel, ign+"/") {
			return true
		}
	}
	return false
}

func isSkippedExportDir(name string) bool {
	return name == ".git" || name == "node_modules" || name == "vendor"
}

func findProhibitedPathViolation(normRel string, prohibited []string) (Violation, bool) {
	for _, pat := range prohibited {
		if strings.Contains(normRel, pat) {
			return Violation{
				Path:    normRel,
				Rule:    "POL-OPENCORE-PROHIBITED-PATH",
				Message: fmt.Sprintf("Prohibited pattern '%s' detected in community release payload", pat),
			}, true
		}
	}
	return Violation{}, false
}

func findProhibitedExtensionViolation(normRel, fileName string) (Violation, bool) {
	lower := strings.ToLower(fileName)
	for _, ext := range DefaultProhibitedExtensions {
		if strings.HasSuffix(lower, ext) {
			return Violation{
				Path:    normRel,
				Rule:    "POL-OPENCORE-PROHIBITED-EXTENSION",
				Message: fmt.Sprintf("Prohibited file extension '%s' detected", ext),
			}, true
		}
	}
	return Violation{}, false
}
