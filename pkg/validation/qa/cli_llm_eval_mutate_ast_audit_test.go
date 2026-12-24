package qa

import (
	"path/filepath"
	"strings"
	"testing"
)

// TestAuditCLILLMEvalMutateBoundaryTargets verifies zero blocking ASTAuditor findings
// across the cmd/zqk/llm, cmd/zqk/eval, and cmd/zqk/mutate boundary test files and this guard.
func TestAuditCLILLMEvalMutateBoundaryTargets(t *testing.T) {
	t.Parallel()
	auditor := NewASTAuditor()
	targets := []string{
		"cmd/zqk/llm/llm_boundary_coverage_test.go",
		"cmd/zqk/eval/eval_boundary_coverage_test.go",
		"cmd/zqk/mutate/mutate_boundary_coverage_test.go",
		"pkg/validation/qa/cli_llm_eval_mutate_ast_audit_test.go",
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

// TestAuditCLILLMEvalMutateBoundaryTargets_NegativeBoundary ensures ASTAuditor fails closed
// when presented with a synthetic swallowed error, proving the guard cannot pass vacuously.
func TestAuditCLILLMEvalMutateBoundaryTargets_NegativeBoundary(t *testing.T) {
	t.Parallel()
	auditor := NewASTAuditor()
	synthetic := strings.Join([]string{
		"package synthetic",
		"",
		"func helper() (string, error) { return \"\", nil }",
		"",
		"func badSwallow() {",
		"\t_, _ = helper()",
		"}",
	}, "\n")
	violations, err := auditor.AuditSource("synthetic_cli_boundary_negative_test.go", synthetic)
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
