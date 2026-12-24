package qa

import (
	"path/filepath"
	"strings"
	"testing"
)

// TestAuditReverseRefPersistTargets verifies zero blocking ASTAuditor findings
// across all storage and CLI files participating in reverse-reference index
// persistence for object ref add/remove.
func TestAuditReverseRefPersistTargets(t *testing.T) {
	t.Parallel()
	auditor := NewASTAuditor()
	targets := []string{
		"pkg/storage/reverse_reference_index_extract.go",
		"pkg/storage/reverse_reference_index_sync.go",
		"pkg/storage/object_storage_cli_durability.go",
		"pkg/storage/reverse_reference_index_persist_mutation_test.go",
		"pkg/cli/rootruntime/runtime.go",
		"cmd/zqk/object/ref.go",
		"cmd/zqk/object/ref_reverse_index_persist_test.go",
		"pkg/validation/qa/reverse_ref_persist_ast_audit_test.go",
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

// TestAuditReverseRefPersistTargets_NegativeBoundary ensures the AST guard
// fails closed when presented with a synthetic swallowed-error violation.
func TestAuditReverseRefPersistTargets_NegativeBoundary(t *testing.T) {
	t.Parallel()
	auditor := NewASTAuditor()
	synthetic := strings.Join([]string{
		"package synthetic",
		"",
		"func helper() error { return nil }",
		"",
		"func badSwallow() {",
		"\t_ = helper()",
		"}",
	}, "\n")
	violations, err := auditor.AuditSource("synthetic_revref_negative_test.go", synthetic)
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
