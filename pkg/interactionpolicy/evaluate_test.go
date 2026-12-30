package interactionpolicy

import (
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/objects"
)

func TestClassifyShell(t *testing.T) {
	t.Parallel()
	cases := []struct {
		cmd  string
		want string
	}{
		{"go test ./pkg/foo -timeout 30s", EventGoTest},
		{"zqk test run TST-EXAMPLE-001", EventGoTest},
		{"git commit -m msg", EventGitCommit},
		{"git worktree add .zqk/worktrees/ATK-1 HEAD", EventGitWorktreeAdd},
		{"git worktree add /tmp/zqk-worktrees/repo/ATK-1 HEAD", ""},
		{"zqk agent orchestrate --plan PRI-1", EventAgentOrchestrate},
		{"zqk agent prepare-context --persona-ref PER-X ATK-1 && zqk agent orchestrate", ""},
		{"zqk agent execute ATK-1", EventAgentExecute},
		{"ls", ""},
	}
	for _, tc := range cases {
		if got := ClassifyShell(tc.cmd); got != tc.want {
			t.Errorf("ClassifyShell(%q)=%q want %q", tc.cmd, got, tc.want)
		}
	}
}

func TestEvaluate_DefaultCatalog(t *testing.T) {
	t.Parallel()
	idle := Evaluate(nil, EventIdle)
	if !idle.Matched || idle.Step == nil || idle.Step.PolicyID != PolicyTPMProcessAdmin {
		t.Fatalf("idle default=%+v", idle)
	}
	if strings.Contains(idle.Step.GuidingStep, "dispatch ORCHESTRATE_PLAN") {
		t.Fatalf("idle must not remint orch: %q", idle.Step.GuidingStep)
	}
	inbox := Evaluate(nil, EventInboxUnacked)
	if !inbox.Matched || inbox.Step == nil || inbox.Step.PolicyID != PolicyTPMProcessAdmin {
		t.Fatalf("inbox default=%+v", inbox)
	}
	if strings.Contains(inbox.Step.GuidingStep, "hourglass-steer the next BLI") {
		t.Fatalf("inbox must not hourglass park/ack theatre: %q", inbox.Step.GuidingStep)
	}
	push := Evaluate(nil, EventPushAhead)
	if !push.Matched || push.Step == nil || push.Step.PolicyID != PolicyTPMProcessAdmin {
		t.Fatalf("push-ahead default=%+v", push)
	}
	if push.Step.CommandHint != HintPushAhead {
		t.Fatalf("push hint=%q", push.Step.CommandHint)
	}
	empty := Evaluate(nil, EventShovelReadyEmpty)
	if !empty.Matched || empty.Step == nil || empty.Step.PolicyID != PolicyTPMGroomAhead {
		t.Fatalf("empty-column default=%+v", empty)
	}
	ahead := Evaluate(nil, EventStratplanAhead)
	if !ahead.Matched || ahead.Step == nil || ahead.Step.PolicyID != PolicyTPMGroomAhead {
		t.Fatalf("stratplan-ahead default=%+v", ahead)
	}
	if !strings.Contains(ahead.Step.GuidingStep, "gen-trace-pipeline") {
		t.Fatalf("stratplan-ahead must name gen-trace-pipeline: %q", ahead.Step.GuidingStep)
	}
}

func TestEvaluate_PersonaFilter(t *testing.T) {
	t.Parallel()
	// Static Floor: persona with a bound catalog policy matches that policy's event
	// and falls back to catalog defaults for other events rather than silencing them.
	p := map[string]any{
		objects.FieldKeyInteractionPolicyRefs: []any{PolicyCommsRemedy},
	}
	idle := Evaluate(p, EventIdle)
	if !idle.Matched || idle.Step == nil || idle.Step.PolicyID != PolicyTPMProcessAdmin {
		t.Fatalf("unmatched event should fall back to catalog default: %+v", idle)
	}
	inbox := Evaluate(p, EventInboxUnacked)
	if !inbox.Matched || inbox.Step == nil || inbox.Step.PolicyID != PolicyTPMProcessAdmin {
		t.Fatalf("inbox should fall back to catalog default: %+v", inbox)
	}
	push := Evaluate(p, EventPushAhead)
	if !push.Matched || push.Step == nil || push.Step.PolicyID != PolicyTPMProcessAdmin {
		t.Fatalf("push-ahead should fall back to catalog default: %+v", push)
	}
	comms := Evaluate(p, EventCommsFail)
	if !comms.Matched || comms.Step.PolicyID != PolicyCommsRemedy {
		t.Fatalf("comms=%+v", comms)
	}
}

func TestEvaluate_CustomPolicyPreservesDefaultGuidance_GH3692(t *testing.T) {
	t.Parallel()
	// Static Floor + Operational Dynamic: binding a custom policy (via interaction_policy_refs
	// or related_object_refs) preserves default guiding-step guidance for all catalog events.
	for _, fieldKey := range []string{objects.FieldKeyInteractionPolicyRefs, objects.FieldKeyRelatedObjectRefs} {
		p := map[string]any{
			fieldKey: []any{"POL-CUSTOM-GUIDANCE-001"},
		}
		for _, tc := range []struct {
			event   string
			wantPol string
		}{
			{EventIdle, PolicyTPMProcessAdmin},
			{EventGoTest, PolicyAdminMembrane},
			{EventGitCommit, PolicyAdminMembrane},
			{EventCommsFail, PolicyCommsRemedy},
		} {
			got := Evaluate(p, tc.event)
			if !got.Matched || got.Step == nil {
				t.Fatalf("%s event=%q: expected matched=true with catalog fallback, got %+v", fieldKey, tc.event, got)
			}
			if got.Step.PolicyID != tc.wantPol {
				t.Fatalf("%s event=%q: PolicyID=%q want %q", fieldKey, tc.event, got.Step.PolicyID, tc.wantPol)
			}
			if strings.TrimSpace(got.Step.GuidingStep) == "" {
				t.Fatalf("%s event=%q: expected non-empty GuidingStep", fieldKey, tc.event)
			}
		}

		// Negative Adversarial Boundary: unknown/blank events remain unmatched even with custom policies bound.
		for _, badEvent := range []string{"", "   ", "not_an_event"} {
			got := Evaluate(p, badEvent)
			if got.Matched || got.Step != nil {
				t.Fatalf("%s badEvent=%q: expected unmatched, got %+v", fieldKey, badEvent, got)
			}
		}
	}
}

func TestEvaluate_UnknownEvent(t *testing.T) {
	t.Parallel()
	got := Evaluate(nil, "not_an_event")
	if got.Matched {
		t.Fatalf("matched unknown: %+v", got)
	}
}
