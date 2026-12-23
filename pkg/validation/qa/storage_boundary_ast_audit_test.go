package qa

import (
	"path/filepath"
	"strings"
	"testing"
)

// TestAuditStorageBoundaryTargets verifies zero blocking ASTAuditor findings across
// pkg/storage/cas and pkg/storage/wal boundary test files and this regression guard.
func TestAuditStorageBoundaryTargets(t *testing.T) {
	t.Parallel()
	auditor := NewASTAuditor()
	targets := []string{
		"pkg/storage/cas/cas_boundary_queues_coverage_test.go",
		"pkg/storage/cas/cas_boundary_recovery_metrics_test.go",
		"pkg/storage/wal/wal_boundary_coverage_test.go",
		"pkg/validation/qa/storage_boundary_ast_audit_test.go",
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

// TestAuditStorageBoundaryTargets_NegativeBoundary ensures ASTAuditor fails closed
// when presented with synthetic swallowed errors, proving the guard cannot pass vacuously.
func TestAuditStorageBoundaryTargets_NegativeBoundary(t *testing.T) {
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
	violations, err := auditor.AuditSource("synthetic_storage_negative_test.go", synthetic)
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
