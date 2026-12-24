package qa

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// TestMigrationASTAudit verifies zero blocking ASTAuditor findings across
// pkg/storage/migration bundled spec migration files and this regression guard.
func TestMigrationASTAudit(t *testing.T) {
	t.Parallel()
	auditor := NewASTAuditor()
	targets := []string{
		"pkg/storage/migration/bundled_object_spec_migration.go",
		"pkg/storage/migration/bundled_object_spec_migration_boundary_test.go",
		"pkg/validation/qa/migration_ast_audit_test.go",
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

// TestMigrationASTAudit_NegativeBoundary verifies ASTAuditor fails closed when
// presented with an injected structural violation in a temporary Go file.
func TestMigrationASTAudit_NegativeBoundary(t *testing.T) {
	t.Parallel()
	auditor := NewASTAuditor()
	tmpPath := filepath.Join(t.TempDir(), "injected_violation_test.go")
	injected := strings.Join([]string{
		"package synthetic",
		"",
		"func injectedViolation() {",
		"\tgo func() {}()",
		"}",
	}, "\n")
	if err := fileutil.WriteFile(tmpPath, []byte(injected), paths.FilePerm600); err != nil {
		t.Fatalf("WriteFile(%s) failed: %v", tmpPath, err)
	}
	violations, err := auditor.AuditFile(tmpPath)
	if err != nil {
		t.Fatalf("AuditFile(%s) failed: %v", tmpPath, err)
	}
	foundBlocking := false
	for _, v := range violations {
		if isBlockingASTSeverity(v.Severity) {
			foundBlocking = true
			break
		}
	}
	if !foundBlocking {
		t.Fatalf("expected ASTAuditor to flag injected structural violation, got violations=%v", violations)
	}
}
