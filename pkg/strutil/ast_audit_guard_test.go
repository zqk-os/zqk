package strutil_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/validation/qa"
)

func TestStrutilFormatters_ASTAuditorZeroHighMedium(t *testing.T) {
	t.Parallel()
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatalf("glob package files: %v", err)
	}
	auditor := qa.NewASTAuditor()
	for _, file := range files {
		violations, err := auditor.AuditFile(file)
		if err != nil {
			t.Fatalf("AuditFile(%s) failed: %v", file, err)
		}
		for _, v := range violations {
			sev := strings.ToLower(v.Severity)
			if sev == "high" || sev == "medium" || sev == "error" {
				t.Errorf("ASTAuditor violation in %s:%d [%s/%s]: %s", file, v.Pos.Line, v.Severity, v.Type, v.Message)
			}
		}
	}
}
