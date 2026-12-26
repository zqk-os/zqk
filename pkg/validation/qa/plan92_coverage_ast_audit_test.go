package qa

import (
	"path/filepath"
	"strings"
	"testing"
)

// TestAuditPlan92CoverageTargets verifies zero blocking ASTAuditor findings across
// all Plan 92 boundary coverage test files and this regression guard.
func TestAuditPlan92CoverageTargets(t *testing.T) {
	t.Parallel()
	auditor := NewASTAuditor()
	targets := []string{
		"pkg/zqkcli/boundary_coverage_test.go",
		"pkg/testdiscovery/boundary_coverage_test.go",
		"pkg/quality/boundary_coverage_test.go",
		"pkg/adapters/huggingface/boundary_coverage_test.go",
		"pkg/validation/qa/plan92_coverage_ast_audit_test.go",
	}
	for _, rel := range targets {
		target := filepath.Join("..", "..", "..", rel)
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

// TestAuditPlan92CoverageTargets_NegativeBoundary verifies ASTAuditor fails closed
// when presented with a synthetic swallowed-error pattern, proving the guard cannot pass vacuously.
func TestAuditPlan92CoverageTargets_NegativeBoundary(t *testing.T) {
	t.Parallel()
	auditor := NewASTAuditor()
	synthetic := strings.Join([]string{
		"package synthetic",
		"",
		"func work() error { return nil }",
		"",
		"func badSwallow() {",
		"\t_ = work()",
		"}",
	}, "\n")
	violations, err := auditor.AuditSource("synthetic_plan92_negative_test.go", synthetic)
	if err != nil {
		t.Fatalf("AuditSource failed: %v", err)
	}
	foundBlocking := false
	for _, v := range violations {
		if isBlockingASTSeverity(v.Severity) {
			foundBlocking = true
			break
		}
	}
	if !foundBlocking {
		t.Fatalf("expected ASTAuditor to flag synthetic swallowed error, got violations=%v", violations)
	}
}
