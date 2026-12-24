package qa

import (
	"path/filepath"
	"strings"
	"testing"
)

// TestStorageWave2ASTAuditZeroViolations verifies zero blocking ASTAuditor findings
// across all Tier-0 storage Wave 2 test files and this regression guard itself.
func TestStorageWave2ASTAuditZeroViolations(t *testing.T) {
	t.Parallel()
	auditor := NewASTAuditor()
	targets := []string{
		"pkg/storage/transaction_commit_wave2_test.go",
		"pkg/storage/high_volume_event_cache_wave2_test.go",
		"pkg/storage/graph_traversal_wave2_test.go",
		"pkg/storage/update_noncas_normal_wave2_test.go",
		"pkg/validation/qa/storage_wave2_ast_audit_test.go",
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

// TestStorageWave2ASTAudit_NegativeBoundary proves the ASTAuditor fails closed
// on synthetic swallowed-error and unmanaged-goroutine anti-patterns.
func TestStorageWave2ASTAudit_NegativeBoundary(t *testing.T) {
	t.Parallel()
	auditor := NewASTAuditor()
	synthetic := strings.Join([]string{
		"package synthetic",
		"",
		"func badStorageWave2Pattern() {",
		"\t_ = helperCall()",
		"\tgo func() {}()",
		"}",
	}, "\n")
	violations, err := auditor.AuditSource("synthetic_storage_wave2_negative_test.go", synthetic)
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
		t.Fatalf("expected ASTAuditor to flag synthetic anti-patterns, got violations=%v", violations)
	}
}
