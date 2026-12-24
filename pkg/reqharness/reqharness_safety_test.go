package reqharness

import (
	"context"
	"strings"
	"testing"
)

func TestVerify_EmptyRequirementsFailClosed(t *testing.T) {
	t.Parallel()

	for _, reqs := range [][]Requirement{nil, {}} {
		rep := Verify(context.Background(), reqs)
		if rep.Verdict != VerdictFail {
			t.Fatalf("expected VerdictFail on empty requirements, got %q", rep.Verdict)
		}
		if len(rep.NextActions) == 0 {
			t.Fatal("expected actionable next_actions on empty requirements")
		}
		if rep.AgentBrief == "" {
			t.Fatal("expected non-empty agent_brief on empty requirements")
		}
	}
}

func TestVerify_WhitespaceIDAndClaimFailClosed(t *testing.T) {
	t.Parallel()

	const pred = "safety_ws:AlwaysPass"
	if err := RegisterPredicate(pred, func(ctx context.Context) error {
		if ctx == nil {
			t.Error("expected non-nil context in predicate")
		}
		return nil
	}); err != nil && !strings.Contains(err.Error(), "already registered") {
		t.Fatalf("RegisterPredicate(%q) unexpected error: %v", pred, err)
	}

	// Test nil ctx normalization + whitespace-only ID and Claim rejection.
	var nilCtx context.Context
	rep := Verify(nilCtx, []Requirement{
		{
			RequirementID: "   \t  ",
			Claim:         "   \n  ",
			TestCriteria:  []Criterion{{ID: "C1", Predicate: pred}},
		},
	})
	if rep.Verdict != VerdictFail {
		t.Fatalf("expected VerdictFail for whitespace-only requirement_id and claim, got %q", rep.Verdict)
	}
	if len(rep.Results) != 1 || rep.Results[0].Verdict != VerdictFail {
		t.Fatalf("expected requirement result verdict FAIL, got %+v", rep.Results)
	}
	if len(rep.Results[0].NextActions) < 2 {
		t.Fatalf("expected both assign-id and write-claim next actions, got %v", rep.Results[0].NextActions)
	}
}
