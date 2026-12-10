package fitness

import "testing"

func TestFitness_CaseAndWhitespaceNormalizationPreventsDemoteBypass(t *testing.T) {
	// Uppercase / whitespace-padded identity/governance kinds must still be protected from autofix demote.
	for _, kind := range []string{"Account", "  priority_plan  ", "ROLE", "Workstream"} {
		if FamilyOfKind(kind) != KindFamilyIdentityGovernance {
			t.Fatalf("expected KindFamilyIdentityGovernance for %q, got %q", kind, FamilyOfKind(kind))
		}
		if AutofixMayDemoteKind(kind) {
			t.Fatalf("expected AutofixMayDemoteKind(%q) to be false", kind)
		}
	}

	precondIssue := []IssueInput{{
		Category: "lifecycle",
		Message:  "Precondition not met for status in_progress",
	}}
	// Uppercase / padded error and terminal statuses must not be demoted on non-illegal-status preconditions.
	for _, st := range []string{"  ", "ERROR", " error ", "Archived", " RESOLVED "} {
		if dec := ShouldDemoteToError("backlog_item", st, precondIssue); dec.Demote {
			t.Fatalf("expected ShouldDemoteToError to skip status %q, got %+v", st, dec)
		}
	}
	// Governance kind with mixed case must never demote even on illegal status.
	illegalIssue := []IssueInput{{
		Category: "lifecycle",
		Message:  "Invalid lifecycle status 'bogus'",
	}}
	if dec := ShouldDemoteToError("Priority_Plan", "active", illegalIssue); dec.Demote {
		t.Fatalf("expected Priority_Plan never to demote, got %+v", dec)
	}
}
