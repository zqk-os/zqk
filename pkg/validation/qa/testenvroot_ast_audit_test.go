package qa

import (
	"path/filepath"
	"strings"
	"testing"
)

// TestTestenvrootASTAudit verifies zero blocking ASTAuditor findings across
// pkg/testenvroot bootstrap optimization deliverables and this guard test.
func TestTestenvrootASTAudit(t *testing.T) {
	t.Parallel()
	auditor := NewASTAuditor()
	targets := []string{
		"pkg/testenvroot/bootstrap.go",
		"pkg/testenvroot/bootstrap_cache_boundary_test.go",
		"pkg/validation/qa/testenvroot_ast_audit_test.go",
	}
	for _, rel := range targets {
		target := filepath.Join("..", "..", "..", rel)
		violations, err := auditor.AuditFile(target)
		if err != nil {
			t.Fatalf("AuditFile(%s) failed: %v", rel, err)
		}
		for _, v := range violations {
			if isBlockingASTSeverity(v.Severity) {
				t.Errorf("blocking AST violation in %s [%s/%s] %s: %s", rel, v.Severity, v.Type, v.Pos, v.Message)
			}
		}
	}
}

// TestTestenvrootASTAudit_NegativeBoundary confirms ASTAuditor fails closed
// when presented with a swallowed error assignment so the guard cannot pass vacuously.
func TestTestenvrootASTAudit_NegativeBoundary(t *testing.T) {
	t.Parallel()
	auditor := NewASTAuditor()
	synthetic := strings.Join([]string{
		"package synthetic",
		"",
		"func copyFixture() error { return nil }",
		"",
		"func badBootstrap() {",
		"\t_ = copyFixture()",
		"}",
	}, "\n")
	violations, err := auditor.AuditSource("synthetic_bootstrap_negative_test.go", synthetic)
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
		t.Fatalf("expected ASTAuditor to flag swallowed error, got violations=%v", violations)
	}
}
