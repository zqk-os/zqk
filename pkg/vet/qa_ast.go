package vet

import (
	"fmt"
	"io/fs"
	"path/filepath"
	"sort"
	"strings"

	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/validation/qa"
)

const (
	suiteQAAST           = "qa_ast"
	qaASTGoSuffix        = ".go"
	qaASTRecursiveToken  = "..."
	qaASTRecursiveSuffix = "/..."
	qaASTDotRecursive    = "./..."
)

type qaASTTarget struct {
	absPath     string
	displayPath string
}

// CheckQAAST runs qa.ASTAuditor against explicit Go source files, existing
// directories, and recursive /... package patterns, mapping truth-sentinel
// blocking severities ("high", "medium", "error") into vet error findings
// while ignoring low-severity advisories.
//
// When files is empty, CheckQAAST falls back to DefaultConfig().QAAST.DefaultTargets
// and fails closed if zero Go files are scanned. Non-.go regular files and missing
// non-.go paths without /... are skipped when explicit targets are provided.
// Missing/unreadable/unparseable .go files and missing or non-directory /...
// base directories fail closed.
func CheckQAAST(projectRoot string, files []string) ([]Finding, error) {
	return checkQAASTWithConfig(projectRoot, DefaultConfig(), files)
}

func checkQAASTWithConfig(projectRoot string, cfg *GatesConfig, files []string) ([]Finding, error) {
	if cfg == nil {
		cfg = DefaultConfig()
	}

	var (
		targets []qaASTTarget
		err     error
	)
	if len(files) == 0 {
		defaultTargets := cfg.QAAST.DefaultTargets
		if len(defaultTargets) == 0 {
			return nil, nil
		}
		targets, err = expandQAASTTargets(projectRoot, defaultTargets, cfg.QAAST.ExcludeTests)
		if err != nil {
			return nil, err
		}
		if len(targets) == 0 {
			return nil, fmt.Errorf("qa_ast default targets (%s) scanned 0 Go files under %s", strings.Join(defaultTargets, ", "), projectRoot)
		}
	} else {
		targets, err = expandQAASTTargets(projectRoot, files, false)
		if err != nil {
			return nil, err
		}
	}

	auditor := qa.NewASTAuditor()
	var findings []Finding
	for _, target := range targets {
		violations, auditErr := auditor.AuditFile(target.absPath)
		if auditErr != nil {
			return nil, fmt.Errorf("qa_ast audit %s: %w", target.displayPath, auditErr)
		}

		for _, v := range violations {
			if !isBlockingQAASTSeverity(v.Severity) {
				continue
			}
			findings = append(findings, Finding{
				CheckID:  qaASTCheckID(v.Type),
				Suite:    suiteQAAST,
				File:     target.displayPath,
				Line:     v.Pos.Line,
				Message:  v.Message,
				Severity: SeverityError,
			})
		}
	}

	return findings, nil
}

func expandQAASTTargets(projectRoot string, files []string, excludeTests bool) ([]qaASTTarget, error) {
	seen := make(map[string]struct{}, len(files))
	targets := make([]qaASTTarget, 0, len(files))
	appendUnique := func(candidate qaASTTarget) {
		if _, dup := seen[candidate.absPath]; dup {
			return
		}
		seen[candidate.absPath] = struct{}{}
		targets = append(targets, candidate)
	}

	for _, raw := range files {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		expanded, err := expandSingleQAASTTarget(projectRoot, trimmed, excludeTests)
		if err != nil {
			return nil, err
		}
		for _, candidate := range expanded {
			appendUnique(candidate)
		}
	}
	return targets, nil
}

func expandSingleQAASTTarget(projectRoot, trimmed string, excludeTests bool) ([]qaASTTarget, error) {
	if baseDir, isRecursive := parseQAASTRecursiveTarget(trimmed); isRecursive {
		absDir, displayDir := resolveQAASTTarget(projectRoot, baseDir)
		info, err := fileutil.Stat(absDir)
		if err != nil {
			return nil, fmt.Errorf("qa_ast target %s: %w", trimmed, err)
		}
		if !info.IsDir() {
			return nil, fmt.Errorf("qa_ast target %s: %s is not a directory", trimmed, displayDir)
		}
		return walkQAASTGoFilesFiltered(projectRoot, absDir, excludeTests)
	}

	if strings.HasSuffix(trimmed, qaASTGoSuffix) {
		absPath, displayPath := resolveQAASTTarget(projectRoot, trimmed)
		return []qaASTTarget{{absPath: absPath, displayPath: displayPath}}, nil
	}

	absPath, _ := resolveQAASTTarget(projectRoot, trimmed)
	info, err := fileutil.Stat(absPath)
	if err == nil && info.IsDir() {
		return walkQAASTGoFilesFiltered(projectRoot, absPath, excludeTests)
	}
	return nil, nil
}

func parseQAASTRecursiveTarget(raw string) (string, bool) {
	slashed := filepath.ToSlash(raw)
	switch {
	case slashed == qaASTRecursiveToken || slashed == qaASTDotRecursive:
		return ".", true
	case strings.HasSuffix(slashed, qaASTRecursiveSuffix):
		base := strings.TrimSuffix(slashed, qaASTRecursiveSuffix)
		if base == "" {
			return "/", true
		}
		return base, true
	default:
		return "", false
	}
}

func walkQAASTGoFiles(projectRoot, absDir string) ([]qaASTTarget, error) {
	return walkQAASTGoFilesFiltered(projectRoot, absDir, false)
}

func walkQAASTGoFilesFiltered(projectRoot, absDir string, excludeTests bool) ([]qaASTTarget, error) {
	var found []qaASTTarget
	err := filepath.WalkDir(absDir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			if path != absDir && isSkippedQAASTDir(d.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		name := d.Name()
		if !strings.HasSuffix(name, qaASTGoSuffix) {
			return nil
		}
		if excludeTests && strings.HasSuffix(name, "_test.go") {
			return nil
		}
		absPath, displayPath := resolveQAASTTarget(projectRoot, path)
		found = append(found, qaASTTarget{absPath: absPath, displayPath: displayPath})
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(found, func(i, j int) bool {
		if found[i].displayPath != found[j].displayPath {
			return found[i].displayPath < found[j].displayPath
		}
		return found[i].absPath < found[j].absPath
	})
	return found, nil
}

func isSkippedQAASTDir(name string) bool {
	if name == "vendor" || name == "testdata" || name == ".git" {
		return true
	}
	return name != "." && name != ".." && strings.HasPrefix(name, ".")
}

func isBlockingQAASTSeverity(severity string) bool {
	switch strings.ToLower(strings.TrimSpace(severity)) {
	case "high", "medium", "error":
		return true
	default:
		return false
	}
}

func qaASTCheckID(violationType string) string {
	t := strings.TrimSpace(violationType)
	if t == "" {
		return suiteQAAST
	}
	return suiteQAAST + "/" + t
}

func resolveQAASTTarget(root, raw string) (string, string) {
	cleaned := filepath.Clean(raw)
	absPath := cleaned
	if !filepath.IsAbs(cleaned) && root != "" {
		absPath = filepath.Join(root, cleaned)
	}
	if root != "" {
		absRoot, err := filepath.Abs(root)
		if err == nil {
			absTarget, targetErr := filepath.Abs(absPath)
			if targetErr == nil {
				rel, relErr := filepath.Rel(absRoot, absTarget)
				if relErr == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
					return absTarget, filepath.ToSlash(rel)
				}
			}
		}
	}
	return absPath, filepath.ToSlash(cleaned)
}
