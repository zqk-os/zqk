package vet

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/zqk-os/zqk/pkg/validation/qa"
)

const suiteQAAST = "qa_ast"

// CheckQAAST runs qa.ASTAuditor against explicit Go source files and maps
// truth-sentinel blocking severities ("high", "medium", "error") into vet
// error findings while ignoring low-severity advisories.
//
// When files is empty, CheckQAAST returns no findings so opt-in shift-left
// runs remain scoped to explicit target files. Non-.go paths are skipped.
// Unreadable or unparseable Go targets fail closed by returning an error.
func CheckQAAST(projectRoot string, files []string) ([]Finding, error) {
	if len(files) == 0 {
		return nil, nil
	}

	auditor := qa.NewASTAuditor()
	seen := make(map[string]struct{}, len(files))
	var findings []Finding

	for _, raw := range files {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" || !strings.HasSuffix(trimmed, ".go") {
			continue
		}

		absPath, displayPath := resolveQAASTTarget(projectRoot, trimmed)
		if _, dup := seen[absPath]; dup {
			continue
		}
		seen[absPath] = struct{}{}

		violations, err := auditor.AuditFile(absPath)
		if err != nil {
			return nil, fmt.Errorf("qa_ast audit %s: %w", displayPath, err)
		}

		for _, v := range violations {
			if !isBlockingQAASTSeverity(v.Severity) {
				continue
			}
			findings = append(findings, Finding{
				CheckID:  qaASTCheckID(v.Type),
				Suite:    suiteQAAST,
				File:     displayPath,
				Line:     v.Pos.Line,
				Message:  v.Message,
				Severity: SeverityError,
			})
		}
	}

	return findings, nil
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
