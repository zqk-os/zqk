package zqksession_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/validation/qa"
)

func TestASTAudit_QuickWinCoverageFiles(t *testing.T) {
	t.Parallel()

	auditor := qa.NewASTAuditor()
	targets := []string{
		filepath.Join("..", "orchestration", "ticker", "ticker.go"),
		filepath.Join("..", "orchestration", "ticker", "boundary_coverage_test.go"),
		filepath.Join("..", "specbuilder", "cli_builders", "boundary_coverage_test.go"),
		"boundary_coverage_test.go",
		"ast_audit_regression_test.go",
	}

	for _, target := range targets {
		violations, err := auditor.AuditFile(target)
		if err != nil {
			t.Fatalf("AuditFile(%s) failed: %v", target, err)
		}
		for _, v := range violations {
			if isBlockingSeverity(v.Severity) {
				t.Errorf("AST violation in %s [%s/%s] %s: %s", target, v.Severity, v.Type, v.Pos, v.Message)
			}
		}
	}
}

func TestASTAudit_NegativeBoundaryRejectsUnmanagedGoroutine(t *testing.T) {
	t.Parallel()

	auditor := qa.NewASTAuditor()
	synthetic := strings.Join([]string{
		"package synthetic",
		"",
		"func unmanaged() {",
		"\tgo func() {}()",
		"}",
	}, "\n")

	violations, err := auditor.AuditSource("synthetic_negative_test.go", synthetic)
	if err != nil {
		t.Fatalf("AuditSource failed: %v", err)
	}
	foundBlocking := false
	for _, v := range violations {
		if isBlockingSeverity(v.Severity) {
			foundBlocking = true
			break
		}
	}
	if !foundBlocking {
		t.Fatalf("expected ASTAuditor to flag synthetic unmanaged goroutine, got %v", violations)
	}
}

func isBlockingSeverity(severity string) bool {
	switch severity {
	case "error", "high", "medium":
		return true
	default:
		return false
	}
}
