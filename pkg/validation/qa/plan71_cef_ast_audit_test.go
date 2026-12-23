package qa

import (
	"path/filepath"
	"strings"
	"testing"
)

// TestAuditPlan71CEFTargets verifies zero blocking ASTAuditor findings across
// pkg/cef post-114 verification deliverables and this regression guard itself.
func TestAuditPlan71CEFTargets(t *testing.T) {
	t.Parallel()
	auditor := NewASTAuditor()
	targets := []string{
		"pkg/cef/follow_up_inventory.go",
		"pkg/cef/post_114_verification_test.go",
		"pkg/validation/qa/plan71_cef_ast_audit_test.go",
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

// TestAuditPlan71CEFTargets_NegativeBoundary verifies ASTAuditor fails closed
// when presented with a synthetic source containing an oversized function or
// unmanaged goroutine, proving the guard cannot pass vacuously.
func TestAuditPlan71CEFTargets_NegativeBoundary(t *testing.T) {
	t.Parallel()
	auditor := NewASTAuditor()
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
		t.Fatalf("expected ASTAuditor to flag synthetic unmanaged goroutine, got violations=%v", violations)
	}
}

func isBlockingASTSeverity(severity string) bool {
	switch severity {
	case "error", "high", "medium":
		return true
	default:
		return false
	}
}
