package lifecycle_test

import (
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/validation/qa"
)

func isBlockingASTSeverity(severity string) bool {
	switch severity {
	case "error", "high", "medium":
		return true
	default:
		return false
	}
}

// TestLifecycleBoundaryTests_ASTAuditorZeroHighMediumViolations enforces zero
// medium, high, or error ASTAuditor findings across the lifecycle boundary test
// files and this regression guard itself.
func TestLifecycleBoundaryTests_ASTAuditorZeroHighMediumViolations(t *testing.T) {
	t.Parallel()

	auditor := qa.NewASTAuditor()
	targets := []string{
		"boundary_coverage_test.go",
		"state_machine_boundary_test.go",
		"boundary_ast_audit_test.go",
	}

	for _, file := range targets {
		violations, err := auditor.AuditFile(file)
		if err != nil {
			t.Fatalf("AuditFile(%s) failed: %v", file, err)
		}
		for _, v := range violations {
			if isBlockingASTSeverity(v.Severity) {
				t.Errorf("AST violation in %s [%s/%s] %s: %s", file, v.Severity, v.Type, v.Pos, v.Message)
			}
		}
	}
}

// TestLifecycleBoundaryTests_ASTAuditorNegativeBoundary verifies ASTAuditor
// fails closed on synthetic blocking patterns so the guard cannot pass vacuously.
func TestLifecycleBoundaryTests_ASTAuditorNegativeBoundary(t *testing.T) {
	t.Parallel()

	auditor := qa.NewASTAuditor()
	synthetic := strings.Join([]string{
		"package synthetic",
		"",
		"func badConcurrency() {",
		"\tgo func() {}()",
		"}",
	}, "\n")

	violations, err := auditor.AuditSource("synthetic_negative_test.go", synthetic)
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
		t.Fatalf("expected ASTAuditor to flag synthetic unmanaged goroutine, got %v", violations)
	}
}
