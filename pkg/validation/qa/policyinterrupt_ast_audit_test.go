package qa

import (
	"path/filepath"
	"strings"
	"testing"
)

// TestAuditPolicyInterruptTargets verifies zero blocking ASTAuditor findings across
// pkg/policyinterrupt WAL implementation, boundary coverage tests, and this regression guard.
func TestAuditPolicyInterruptTargets(t *testing.T) {
	t.Parallel()
	auditor := NewASTAuditor()
	targets := []string{
		"pkg/policyinterrupt/wal.go",
		"pkg/policyinterrupt/boundary_coverage_test.go",
		"pkg/policyinterrupt/compact_durability_test.go",
		"pkg/policyinterrupt/wal_edge_coverage_test.go",
		"pkg/policyinterrupt/wal_test.go",
		"pkg/validation/qa/policyinterrupt_ast_audit_test.go",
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

// TestAuditPolicyInterruptTargets_NegativeBoundary verifies ASTAuditor fails closed
// when presented with a synthetic swallowed-error pattern, proving the guard cannot pass vacuously.
func TestAuditPolicyInterruptTargets_NegativeBoundary(t *testing.T) {
	t.Parallel()
	auditor := NewASTAuditor()
	synthetic := strings.Join([]string{
		"package synthetic",
		"",
		"func helper() error { return nil }",
		"",
		"func swallowedErr() {",
		"\t_ = helper()",
		"}",
	}, "\n")
	violations, err := auditor.AuditSource("synthetic_policyinterrupt_negative_test.go", synthetic)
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
