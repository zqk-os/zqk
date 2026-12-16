package qa

import "testing"

func TestAuditPriorityPlanMembershipAndLifecycle(t *testing.T) {
	t.Parallel()
	auditor := NewASTAuditor()
	for _, target := range []string{
		"../priority_plan_membership.go",
		"../go_validator_preconditions.go",
		"../constants.go",
	} {
		violations, err := auditor.AuditFile(target)
		if err != nil {
			t.Fatalf("AuditFile(%s) failed: %v", target, err)
		}
		for _, v := range violations {
			if v.Severity == "error" || v.Severity == "high" || v.Severity == "medium" {
				t.Errorf("unwanted AST violation [%s] %s: %s", v.Severity, v.Pos, v.Message)
			}
		}
	}
}
