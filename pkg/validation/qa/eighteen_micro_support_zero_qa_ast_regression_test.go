package qa

import (
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// TestAuditEighteenMicroSupportZeroQAAST verifies zero blocking ASTAuditor
// findings across every Go source and test file in the 18 micro and
// core-support packages (Plan 121) and this regression guard itself.
func TestAuditEighteenMicroSupportZeroQAAST(t *testing.T) {
	t.Parallel()
	auditor := NewASTAuditor()
	repoRoot := filepath.Join("..", "..", "..")

	packageDirs := []string{
		"pkg/projecttemp",
		"pkg/tracing",
		"pkg/storagetesting",
		"pkg/reqharness",
		"pkg/metricpack",
		"pkg/bundle",
		"pkg/objectget",
		"pkg/idebridge",
		"pkg/contextevents",
		"pkg/supply",
		"pkg/objectcreate",
		"pkg/nildecode",
		"pkg/gantt",
		"pkg/ci",
		"pkg/aliases",
		"pkg/testing",
		"pkg/processing",
		"pkg/shockwave",
	}

	targets := make([]string, 0, 128)
	for _, dir := range packageDirs {
		matches, err := filepath.Glob(filepath.Join(repoRoot, dir, "*.go"))
		if err != nil {
			t.Fatalf("filepath.Glob(%s) failed: %v", dir, err)
		}
		if len(matches) == 0 {
			t.Fatalf("expected at least one Go file in %s", dir)
		}
		sort.Strings(matches)
		targets = append(targets, matches...)
	}

	selfPath := filepath.Join(repoRoot, "pkg/validation/qa/eighteen_micro_support_zero_qa_ast_regression_test.go")
	targets = append(targets, selfPath)

	for _, target := range targets {
		rel, err := filepath.Rel(repoRoot, target)
		if err != nil {
			rel = target
		}
		violations, err := auditor.AuditFile(target)
		if err != nil {
			t.Fatalf("AuditFile(%s) failed: %v", rel, err)
		}
		for _, v := range violations {
			if isBlockingASTSeverity(v.Severity) {
				t.Errorf("unwanted AST violation in %s [%s/%s] %s: %s", rel, v.Severity, v.Type, v.Pos, v.Message)
			}
		}
	}
}

// TestAuditEighteenMicroSupportZeroQAAST_NegativeBoundary verifies ASTAuditor
// fails closed on synthetic swallowed-error and unmanaged-goroutine patterns so
// the regression guard cannot pass vacuously.
func TestAuditEighteenMicroSupportZeroQAAST_NegativeBoundary(t *testing.T) {
	t.Parallel()
	auditor := NewASTAuditor()
	synthetic := strings.Join([]string{
		"package synthetic",
		"",
		"func work() error { return nil }",
		"",
		"func badPatterns() {",
		"\t_ = work()",
		"\tgo func() {",
		"\t\t_ = work()",
		"\t}()",
		"}",
	}, "\n")

	violations, err := auditor.AuditSource("synthetic_eighteen_micro_support_negative_test.go", synthetic)
	if err != nil {
		t.Fatalf("AuditSource failed: %v", err)
	}

	seenErrorDebt := false
	seenConcurrency := false
	for _, v := range violations {
		if !isBlockingASTSeverity(v.Severity) {
			continue
		}
		switch v.Type {
		case "error_handling_debt":
			seenErrorDebt = true
		case "concurrency_violation":
			seenConcurrency = true
		}
	}
	if !seenErrorDebt || !seenConcurrency {
		t.Fatalf("expected both error_handling_debt and concurrency_violation blocking findings, got %v", violations)
	}
}
