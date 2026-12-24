package scheduler_test

import (
	"testing"

	"github.com/zqk-os/zqk/pkg/validation/qa"
)

func TestWave1_ASTAudit_ZeroMediumHighErrorViolations(t *testing.T) {
	t.Parallel()
	auditor := qa.NewASTAuditor()
	targetFiles := []string{
		"handlers_mesh_lease_supervision_wave1_test.go",
		"handlers_metrics_cleanup_wave1_test.go",
		"handlers_retention_cleanup_wave1_test.go",
		"handlers_retention_max_count_wave1_test.go",
		"wave1_ast_audit_regression_test.go",
	}

	for _, file := range targetFiles {
		violations, err := auditor.AuditFile(file)
		if err != nil {
			t.Fatalf("AST audit failed for %s: %v", file, err)
		}
		for _, v := range violations {
			switch v.Severity {
			case "high", "medium", "error":
				t.Errorf("AST violation [%s/%s] in %s at %s: %s", v.Severity, v.Type, file, v.Pos, v.Message)
			}
		}
	}
}
