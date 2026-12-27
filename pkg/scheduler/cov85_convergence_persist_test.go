package scheduler

import (
	"testing"

	"github.com/zqk-os/zqk/pkg/objects"
)

var cov85DegradedSnap = &TestBundleConvergenceSnapshot{LinesInWindow: 0, DeltaAssessment: "unknown"}

func TestCov85PreservePhaseOnDegradedSnapshot_LeavesBodyWhenNotApplicable(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name     string
		existing map[string]any
		body     map[string]any
		snap     *TestBundleConvergenceSnapshot
		want     any
	}{
		{"nil snapshot", map[string]any{objects.FieldKeyCurrentPhase: "c6_exit"}, map[string]any{objects.FieldKeyCurrentPhase: "c1_scope"}, nil, "c1_scope"},
		{"existing phase empty", map[string]any{}, map[string]any{objects.FieldKeyCurrentPhase: "c1_scope"}, cov85DegradedSnap, "c1_scope"},
		{"unknown existing phase", map[string]any{objects.FieldKeyCurrentPhase: "c9_bogus"}, map[string]any{objects.FieldKeyCurrentPhase: "c1_scope"}, cov85DegradedSnap, "c1_scope"},
		{"existing phase earlier", map[string]any{objects.FieldKeyCurrentPhase: "c2_triage"}, map[string]any{objects.FieldKeyCurrentPhase: "c4_act"}, cov85DegradedSnap, "c4_act"},
	}
	for _, tc := range cases {
		MergeObjectUpdateBodyPreservingCurrentPhaseOnDegradedSnapshot(tc.existing, tc.body, tc.snap)
		if got := tc.body[objects.FieldKeyCurrentPhase]; got != tc.want {
			t.Errorf("%s: current_phase = %v, want %v", tc.name, got, tc.want)
		}
	}
	if isDegradedHealthSnapshot(nil) {
		t.Error("nil snapshot must not count as degraded")
	}
}

func TestCov85PreservePhaseOnDegradedSnapshot_NonMapActivityTailUntouched(t *testing.T) {
	t.Parallel()
	existing := map[string]any{objects.FieldKeyCurrentPhase: string(PhaseC6Exit)}
	body := map[string]any{
		objects.FieldKeyCurrentPhase: string(PhaseC1Scope),
		objects.FieldKeyActivityLog:  []any{"legacy string entry"},
	}
	MergeObjectUpdateBodyPreservingCurrentPhaseOnDegradedSnapshot(existing, body, cov85DegradedSnap)
	if got := body[objects.FieldKeyCurrentPhase]; got != string(PhaseC6Exit) {
		t.Fatalf("current_phase = %v, want preserved %s", got, PhaseC6Exit)
	}
	if al, _ := body[objects.FieldKeyActivityLog].([]any); len(al) != 1 || al[0] != "legacy string entry" {
		t.Fatalf("non-map activity tail must be left alone, got %#v", body[objects.FieldKeyActivityLog])
	}
}

func TestCov85OperatorNextAction_NilInputsAndPromptFallbacks(t *testing.T) {
	t.Parallel()
	MergeObjectUpdateBodyPreservingOperatorNextAction(nil, map[string]any{})
	body := map[string]any{objects.FieldKeyNextAction: "No failing outcomes in this window."}
	MergeObjectUpdateBodyPreservingOperatorNextAction(map[string]any{objects.FieldKeyNextAction: "triage drift"}, body)
	if body[objects.FieldKeyNextAction] != "triage drift" {
		t.Fatalf("operator handoff not preserved: %v", body[objects.FieldKeyNextAction])
	}

	sug := map[string]any{objects.FieldKeyNextAction: "  No failing outcomes in this window.  "}
	cases := []struct {
		name     string
		existing map[string]any
		want     string
	}{
		{"no existing session", nil, "No failing outcomes in this window."},
		{"existing next_action blank", map[string]any{objects.FieldKeyNextAction: "  "}, "No failing outcomes in this window."},
		{"existing is not handoff", map[string]any{objects.FieldKeyNextAction: "short note"}, "No failing outcomes in this window."},
	}
	for _, tc := range cases {
		if got := AgentPromptPreferredNextAction(tc.existing, sug); got != tc.want {
			t.Errorf("%s: AgentPromptPreferredNextAction = %q, want %q", tc.name, got, tc.want)
		}
	}
	if got := AgentPromptPreferredNextAction(map[string]any{objects.FieldKeyNextAction: "triage"}, nil); got != "" {
		t.Errorf("nil suggestion must yield empty next_action, got %q", got)
	}
}

func TestCov85NextActionClassifiers_BlankAndFreeText(t *testing.T) {
	t.Parallel()
	if isOperatorHandoffNextAction("   ") {
		t.Error("blank text must not be an operator handoff")
	}
	if isMeasurementOnlyNextActionText("   ") {
		t.Error("blank text must not be measurement-only")
	}
	if isMeasurementOnlyNextActionText("Rebase the release branch and rerun CI.") {
		t.Error("free-form guidance must not be measurement-only")
	}
	const trig = "Trigger queue has pending work; wait for bundle jobs to drain before treating empty failing_fingerprints_now as final. "
	if !isMeasurementOnlyNextActionText(trig + "No failing outcomes in this window.") {
		t.Error("trigger-queue prefix plus a bundle hint must be measurement-only")
	}
	if isMeasurementOnlyNextActionText(trig + "custom operator words") {
		t.Error("trigger-queue prefix plus custom text must not be measurement-only")
	}
}
