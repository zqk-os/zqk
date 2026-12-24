package llm_test

import (
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/validation/qa"
)

func isBlockingSeverity(severity string) bool {
	switch severity {
	case "error", "high", "medium":
		return true
	default:
		return false
	}
}

// TestLLMTestFiles_ZeroASTAuditorViolations proves all new hermetic test files
// pass qa.ASTAuditor with zero medium, high, or error findings.
func TestLLMTestFiles_ZeroASTAuditorViolations(t *testing.T) {
	t.Parallel()

	auditor := qa.NewASTAuditor()
	targets := []string{
		"resilient_timeout_boundary_test.go",
		"adapters_async_boundary_test.go",
		"ast_audit_regression_test.go",
	}
	for _, file := range targets {
		violations, err := auditor.AuditFile(file)
		if err != nil {
			t.Fatalf("AuditFile(%s) failed: %v", file, err)
		}
		for _, v := range violations {
			if isBlockingSeverity(v.Severity) {
				t.Errorf("blocking AST violation in %s [%s/%s] %s: %s", file, v.Severity, v.Type, v.Pos, v.Message)
			}
		}
	}
}

// TestLLMTestFiles_ASTAuditorNegativeBoundary verifies the AST audit check
// cannot pass vacuously by asserting a synthetic unmanaged goroutine is flagged.
func TestLLMTestFiles_ASTAuditorNegativeBoundary(t *testing.T) {
	t.Parallel()

	auditor := qa.NewASTAuditor()
	synthetic := strings.Join([]string{
		"package synthetic",
		"",
		"func leakyWorker() {",
		"\tgo func() {}()",
		"}",
	}, "\n")
	violations, err := auditor.AuditSource("synthetic_negative_test.go", synthetic)
	if err != nil {
		t.Fatalf("AuditSource failed: %v", err)
	}
	found := false
	for _, v := range violations {
		if isBlockingSeverity(v.Severity) {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected ASTAuditor to flag synthetic unmanaged goroutine, got %+v", violations)
	}
}
