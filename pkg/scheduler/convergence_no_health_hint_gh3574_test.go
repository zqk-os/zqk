package scheduler

import (
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/validation/qa"
)

// TestConvergenceEmptyWindowHint_NamesHealthProducers_GH3574 reproduces GH-3574: the empty-window hint named only
// scheduler test bundles, not `zqk test run`, so operators could not tell what records health lines.
func TestConvergenceEmptyWindowHint_NamesHealthProducers_GH3574(t *testing.T) {
	snap := BuildTestBundleConvergenceSnapshot("", nil)
	if snap.NextActionHint != ConvergenceNoHealthLinesHint {
		t.Fatalf("empty-window hint = %q, want ConvergenceNoHealthLinesHint", snap.NextActionHint)
	}
	for _, want := range []string{"zqk test run <TEST_CASE_ID>", "zqk test run --all", "zqk scheduler start", "--limit"} {
		if !strings.Contains(snap.NextActionHint, want) {
			t.Errorf("empty-window hint %q does not mention %q", snap.NextActionHint, want)
		}
	}
	if snap.ReadyForSessionCompletion {
		t.Fatalf("empty window must not be ready for session completion")
	}
	for _, s := range []string{ConvergenceNoHealthLinesHint, "No health lines in window; widen --limit or run scheduler test bundles."} {
		if !isMeasurementOnlyNextActionText(s) {
			t.Errorf("isMeasurementOnlyNextActionText(%q) = false, want true", s)
		}
	}
}

func TestConvergenceGH3574TouchedFiles_ASTAuditorZeroViolations(t *testing.T) {
	t.Parallel()
	auditor := qa.NewASTAuditor()
	for _, file := range []string{"convergence_testbundle.go", "convergence_persist_next_action.go", "convergence_no_health_hint_gh3574_test.go"} {
		violations, err := auditor.AuditFile(file)
		if err != nil {
			t.Fatalf("AuditFile(%s): %v", file, err)
		}
		for _, v := range violations {
			sev := strings.ToLower(v.Severity)
			if sev == "high" || sev == "medium" || sev == "error" {
				t.Errorf("ASTAuditor violation in %s:%d [%s/%s]: %s", file, v.Pos.Line, v.Severity, v.Type, v.Message)
			}
		}
	}
}
