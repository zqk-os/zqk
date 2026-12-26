package cli_test

import (
	"path/filepath"
	"runtime"
	"testing"

	"github.com/zqk-os/zqk/pkg/validation/qa"
)

func TestASTAudit_Plan91NewTestFiles(t *testing.T) {
	t.Parallel()

	_, currentFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("failed to resolve caller path")
	}
	dir := filepath.Dir(currentFile)
	auditor := qa.NewASTAuditor()

	targets := []string{
		"session_token_validation_test.go",
		"shared_command_setup_test.go",
		"yaml_marshal_coverage_test.go",
		"processor_coverage_test.go",
		"ast_audit_regression_test.go",
	}

	for _, name := range targets {
		path := filepath.Join(dir, name)
		violations, err := auditor.AuditFile(path)
		if err != nil {
			t.Fatalf("AuditFile(%s) failed: %v", name, err)
		}
		for _, v := range violations {
			switch v.Severity {
			case "high", "medium", "error":
				t.Errorf("AST audit blocking violation in %s [%s/%s] %s: %s", name, v.Severity, v.Type, v.Pos, v.Message)
			}
		}
	}
}
