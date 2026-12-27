package system

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/validation/qa"
)

func TestCov85CheckASTGuard_TestFilesHaveZeroHighMediumViolations(t *testing.T) {
	files, err := filepath.Glob("cov85_check_*_test.go")
	if err != nil {
		t.Fatalf("glob cov85 test files: %v", err)
	}
	if len(files) < 11 {
		t.Fatalf("expected the cov85 system-check test files, found %d: %v", len(files), files)
	}
	auditor := qa.NewASTAuditor()
	for _, file := range files {
		violations, auditErr := auditor.AuditFile(file)
		if auditErr != nil {
			t.Fatalf("AuditFile(%s): %v", file, auditErr)
		}
		for _, v := range violations {
			sev := strings.ToLower(v.Severity)
			if sev == "high" || sev == "medium" || sev == "error" {
				t.Errorf("ASTAuditor violation in %s:%d [%s/%s]: %s", file, v.Pos.Line, sev, v.Type, v.Message)
			}
		}
	}
}
