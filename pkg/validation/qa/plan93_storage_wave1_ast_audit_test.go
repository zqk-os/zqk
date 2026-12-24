package qa

import (
	"path/filepath"
	"strings"
	"testing"
)

// TestAuditPlan93StorageWave1Targets verifies zero blocking ASTAuditor findings across
// all files added or modified in Plan 93 Tier-0 pkg/storage Wave 1 coverage elevation.
func TestAuditPlan93StorageWave1Targets(t *testing.T) {
	t.Parallel()
	auditor := NewASTAuditor()
	targets := []string{
		"pkg/storage/object_storage_file_list_impl.go",
		"pkg/storage/wave1_test_helpers_test.go",
		"pkg/storage/file_list_wave1_test.go",
		"pkg/storage/graph_validation_wave1_test.go",
		"pkg/storage/file_rename_move_wave1_test.go",
		"pkg/validation/qa/plan93_storage_wave1_ast_audit_test.go",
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

// TestAuditPlan93StorageWave1Targets_NegativeBoundary proves the ASTAuditor guard
// fails closed on a synthetic swallowed-error violation.
func TestAuditPlan93StorageWave1Targets_NegativeBoundary(t *testing.T) {
	t.Parallel()
	auditor := NewASTAuditor()
	synthetic := strings.Join([]string{
		"package synthetic",
		"",
		"func doWork() error { return nil }",
		"",
		"func ignoreErr() {",
		"\t_ = doWork()",
		"}",
	}, "\n")
	violations, err := auditor.AuditSource("synthetic_wave1_negative_test.go", synthetic)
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
