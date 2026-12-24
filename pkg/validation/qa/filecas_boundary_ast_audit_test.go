package qa

import (
	"path/filepath"
	"strings"
	"testing"
)

// TestFileCASBoundaryASTAudit verifies zero blocking ASTAuditor findings across
// pkg/storage/filecas boundary tests and this regression guard itself.
func TestFileCASBoundaryASTAudit(t *testing.T) {
	t.Parallel()
	auditor := NewASTAuditor()
	targets := []string{
		"pkg/storage/filecas/filecas_boundary_crud_test.go",
		"pkg/storage/filecas/filecas_boundary_index_chunk_test.go",
		"pkg/validation/qa/filecas_boundary_ast_audit_test.go",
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

// TestFileCASBoundaryASTAudit_NegativeBoundary verifies ASTAuditor fails closed
// when presented with a synthetic source containing an intentional violation,
// proving the guard cannot pass vacuously.
func TestFileCASBoundaryASTAudit_NegativeBoundary(t *testing.T) {
	t.Parallel()
	auditor := NewASTAuditor()
	synthetic := strings.Join([]string{
		"package synthetic",
		"",
		"func badConcurrency() {",
		"\tgo func() {}()",
		"}",
	}, "\n")
	violations, err := auditor.AuditSource("synthetic_filecas_negative_test.go", synthetic)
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
