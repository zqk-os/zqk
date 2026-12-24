package scheduler

import (
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/validation/qa"
)

func isWave2BlockingASTSeverity(severity string) bool {
	switch severity {
	case "error", "high", "medium":
		return true
	default:
		return false
	}
}

// TestWave2_ASTAuditorZeroBlockingViolations verifies zero medium, high, or
// error ASTAuditor findings across all Wave 2 scheduler test files and this
// regression guard itself.
func TestWave2_ASTAuditorZeroBlockingViolations(t *testing.T) {
	t.Parallel()

	auditor := qa.NewASTAuditor()
	targets := []string{
		"handlers_audit_aggregation_wave2_test.go",
		"pid_file_wave2_test.go",
		"handlers_cap_dispatch_wave2_test.go",
		"handlers_run_wrapper_execution_wave2_test.go",
		"wave2_ast_audit_regression_test.go",
	}

	for _, file := range targets {
		violations, err := auditor.AuditFile(file)
		if err != nil {
			t.Fatalf("AuditFile(%s) failed: %v", file, err)
		}
		for _, v := range violations {
			if isWave2BlockingASTSeverity(v.Severity) {
				t.Errorf("AST violation in %s [%s/%s] %s: %s", file, v.Severity, v.Type, v.Pos, v.Message)
			}
		}
	}
}

// TestWave2_ASTAuditorNegativeBoundary verifies ASTAuditor fails closed on a
// synthetic unmanaged goroutine so the Wave 2 guard cannot pass vacuously.
func TestWave2_ASTAuditorNegativeBoundary(t *testing.T) {
	t.Parallel()

	auditor := qa.NewASTAuditor()
	synthetic := strings.Join([]string{
		"package synthetic",
		"",
		"func unmanagedConcurrency() {",
		"\tgo func() {}()",
		"}",
	}, "\n")

	violations, err := auditor.AuditSource("synthetic_wave2_negative_test.go", synthetic)
	if err != nil {
		t.Fatalf("AuditSource failed: %v", err)
	}

	foundBlocking := false
	for _, v := range violations {
		if isWave2BlockingASTSeverity(v.Severity) {
			foundBlocking = true
			break
		}
	}
	if !foundBlocking {
		t.Fatalf("expected ASTAuditor to flag synthetic unmanaged goroutine, got %v", violations)
	}
}
