package object

import (
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/validation/qa"
)

func TestParkClusterLimitArtifacts_ASTAuditorZeroHighMedium(t *testing.T) {
	t.Parallel()
	auditor := qa.NewASTAuditor()
	for _, file := range []string{
		"park.go",
		"park_cluster_limit_test.go",
		"../../../pkg/lifecycle/stage_membrane.go",
		"../../../pkg/lifecycle/stage_membrane_bounds.go",
		"../../../pkg/lifecycle/stage_membrane_bounds_test.go",
	} {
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
