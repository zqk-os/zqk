package qa

import (
	"path/filepath"
	"strings"
	"testing"
)

// TestInstanceBuildersASTAudit verifies zero blocking ASTAuditor findings across
// the modified and added instance_builders spec resolution deliverables and this guard test.
func TestInstanceBuildersASTAudit(t *testing.T) {
	t.Parallel()
	auditor := NewASTAuditor()
	targets := []string{
		"pkg/specbuilder/instance_builders/enum_codegen.go",
		"pkg/specbuilder/instance_builders/find_spec_path_hermetic_test.go",
		"pkg/validation/qa/instance_builders_ast_audit_test.go",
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

// TestInstanceBuildersASTAudit_NegativeBoundary confirms ASTAuditor fails closed
// when presented with a swallowed error assignment so the guard cannot pass vacuously.
func TestInstanceBuildersASTAudit_NegativeBoundary(t *testing.T) {
	t.Parallel()
	auditor := NewASTAuditor()
	synthetic := strings.Join([]string{
		"package synthetic",
		"",
		"func loadSpec() error { return nil }",
		"",
		"func badResolve() {",
		"\t_ = loadSpec()",
		"}",
	}, "\n")
	violations, err := auditor.AuditSource("synthetic_instance_builders_negative_test.go", synthetic)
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
