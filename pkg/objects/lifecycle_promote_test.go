package objects

import (
	"reflect"
	"testing"
)

func TestPromoteTransitionTargets(t *testing.T) {
	// Nil lifecycle or empty current
	if targets := PromoteTransitionTargets(nil, "active"); len(targets) != 0 {
		t.Errorf("expected empty targets for nil lifecycle, got %v", targets)
	}
	if targets := PromoteTransitionTargets(&Lifecycle{}, ""); len(targets) != 0 {
		t.Errorf("expected empty targets for empty current, got %v", targets)
	}

	lc := &Lifecycle{
		Transitions: []Transition{
			{From: "planned", To: "in_progress", Manual: true, Auto: false},
			{From: "planned", To: "archived", Manual: false, Auto: true},     // auto-only: excluded
			{From: "planned", To: "complete", Manual: true, Auto: true},      // dual: included
			{From: "*", To: "rejected", Manual: true, Auto: false},           // wildcard: included
			{From: "planned", To: ""},                                        // empty To: skipped
			{From: "in_progress", To: "complete", Manual: true, Auto: false}, // from mismatch: skipped
		},
	}

	targets := PromoteTransitionTargets(lc, "planned")
	if _, ok := targets["in_progress"]; !ok {
		t.Errorf("expected in_progress in targets")
	}
	if _, ok := targets["complete"]; !ok {
		t.Errorf("expected complete in targets")
	}
	if _, ok := targets["rejected"]; !ok {
		t.Errorf("expected rejected in targets")
	}
	if _, ok := targets["archived"]; ok {
		t.Errorf("archived should be excluded because it is auto-only")
	}
}

func TestTransitionIsAutoOnly(t *testing.T) {
	if !TransitionIsAutoOnly(Transition{Auto: true, Manual: false}) {
		t.Error("expected true for Auto && !Manual")
	}
	if TransitionIsAutoOnly(Transition{Auto: true, Manual: true}) {
		t.Error("expected false for Auto && Manual")
	}
	if TransitionIsAutoOnly(Transition{Auto: false, Manual: true}) {
		t.Error("expected false for !Auto && Manual")
	}
}

func TestTransitionClearFields(t *testing.T) {
	if got := TransitionClearFields(nil, "a", "b"); got != nil {
		t.Errorf("expected nil for nil lifecycle")
	}
	if got := TransitionClearFields(&Lifecycle{}, "", "b"); got != nil {
		t.Errorf("expected nil for empty from")
	}
	if got := TransitionClearFields(&Lifecycle{}, "a", ""); got != nil {
		t.Errorf("expected nil for empty to")
	}

	lc := &Lifecycle{
		Transitions: []Transition{
			{
				From:   "active",
				To:     "complete",
				Manual: true,
				SideEffects: []TransitionSideEffect{
					{Clear: "active_order"},
					{Clear: ""},
					{Clear: "assigned_to"},
				},
			},
			{
				From:   "active",
				To:     "archived",
				Auto:   true,
				Manual: false, // auto-only, skipped
				SideEffects: []TransitionSideEffect{
					{Clear: "some_field"},
				},
			},
		},
	}

	cleared := TransitionClearFields(lc, "active", "complete")
	want := []string{"active_order", "assigned_to"}
	if !reflect.DeepEqual(cleared, want) {
		t.Errorf("TransitionClearFields got %v, want %v", cleared, want)
	}

	// Auto-only edge returns nil
	if clearedAuto := TransitionClearFields(lc, "active", "archived"); clearedAuto != nil {
		t.Errorf("expected nil for auto-only edge, got %v", clearedAuto)
	}

	// Non-matching edge returns nil
	if clearedNone := TransitionClearFields(lc, "planned", "complete"); clearedNone != nil {
		t.Errorf("expected nil for non-matching edge, got %v", clearedNone)
	}
}

func TestDemoteTransitionTargetsAndPath(t *testing.T) {
	personaLC := &Lifecycle{
		ObjectType: KindPersona,
		Statuses: []Status{
			{Value: "conceptual", Preliminary: true},
			{Value: "originated"},
			{Value: "proposed"},
			{Value: "approved"},
			{Value: "in_progress"},
			{Value: "implemented", Terminal: true},
			{Value: "archived", Terminal: true, Archive: true},
			{Value: "error", System: true},
		},
		Transitions: []Transition{
			{From: "conceptual", To: "originated", Manual: true},
			{From: "originated", To: "proposed", Manual: true, Auto: true},
			{From: "proposed", To: "approved", Manual: true},
			{From: "approved", To: "in_progress", Manual: true},
			{From: "in_progress", To: "implemented", Manual: true},
			{From: "implemented", To: "approved", Manual: true},
			{From: "in_progress", To: "approved", Manual: true},
			{From: "approved", To: "proposed", Manual: true},
			{From: "*", To: "archived", Manual: true},
			{From: "*", To: "error", Auto: true},
		},
		PercentComplete: PercentCompleteConfig{
			DefaultByStatus: map[string]any{
				"conceptual":  0,
				"originated":  5,
				"proposed":    15,
				"approved":    25,
				"in_progress": 50,
				"implemented": 100,
				"archived":    100,
				"error":       0,
			},
		},
	}

	if got := DemoteTransitionTargets(personaLC, "implemented"); !reflect.DeepEqual(got, []string{"approved"}) {
		t.Fatalf("DemoteTransitionTargets(implemented) = %v, want [approved]", got)
	}
	if got := ReachableDemoteTargets(personaLC, "implemented"); !reflect.DeepEqual(got, []string{"approved", "proposed"}) {
		t.Fatalf("ReachableDemoteTargets(implemented) = %v, want [approved proposed]", got)
	}

	path, ok := DemotePath(personaLC, "implemented", "approved")
	if !ok || !reflect.DeepEqual(path, []string{"approved"}) {
		t.Fatalf("DemotePath(implemented, approved) = (%v, %v), want ([approved], true)", path, ok)
	}
	path, ok = DemotePath(personaLC, "implemented", "proposed")
	if !ok || !reflect.DeepEqual(path, []string{"approved", "proposed"}) {
		t.Fatalf("DemotePath(implemented, proposed) = (%v, %v), want ([approved proposed], true)", path, ok)
	}
	if path, ok := DemotePath(personaLC, "implemented", "conceptual"); ok || len(path) != 0 {
		t.Fatalf("DemotePath(implemented, conceptual) = (%v, %v), want (nil, false)", path, ok)
	}
	if path, ok := DemotePath(personaLC, "approved", "implemented"); ok || len(path) != 0 {
		t.Fatalf("DemotePath(approved, implemented) = (%v, %v), want (nil, false)", path, ok)
	}
}

func TestDemotePath_PriorityPlanHaltedTargets_GH3712(t *testing.T) {
	t.Parallel()

	planLC := &Lifecycle{
		ObjectType: KindPriorityPlan,
		Statuses: []Status{
			{Value: "grooming", Role: LifecycleRoleGrooming},
			{Value: "active", Role: LifecycleRoleShovelReady},
			{Value: "in_progress", Role: LifecycleRoleExecutionLocked},
			{Value: "paused", Role: LifecycleRoleHalted},
			{Value: "blocked", Role: LifecycleRoleHalted},
			{Value: "complete", Terminal: true, WorkDone: true, Role: LifecycleRoleTerminal},
		},
		Transitions: []Transition{
			{From: "grooming", To: "active", Manual: true},
			{From: "active", To: "in_progress", Manual: true, Auto: true},
			{From: "active", To: "paused", Manual: true},
			{From: "active", To: "blocked", Manual: true},
			{From: "in_progress", To: "paused", Manual: true},
			{From: "in_progress", To: "blocked", Manual: true},
			{From: "paused", To: "in_progress", Manual: true, Auto: true},
			{From: "blocked", To: "in_progress", Manual: true, Auto: true},
			{From: "in_progress", To: "complete", Manual: true, Auto: true},
		},
		PercentComplete: PercentCompleteConfig{
			DefaultByStatus: map[string]any{
				"grooming":    25,
				"active":      "calculated",
				"in_progress": 85,
				"paused":      "calculated",
				"blocked":     "calculated",
				"complete":    100,
			},
		},
	}

	// Bare demote must not auto-pick halted statuses.
	if got := DemoteTransitionTargets(planLC, "in_progress"); len(got) != 0 {
		t.Fatalf("DemoteTransitionTargets(in_progress) = %v, want empty", got)
	}

	// Explicit --to paused and --to blocked are reachable from both in_progress and active (GH #3689).
	for _, from := range []string{"in_progress", "active"} {
		for _, target := range []string{"paused", "blocked"} {
			path, ok := DemotePath(planLC, from, target)
			if !ok || !reflect.DeepEqual(path, []string{target}) {
				t.Fatalf("DemotePath(%s, %s) = (%v, %v), want ([%s], true)", from, target, path, ok, target)
			}
		}
	}

	// Negative boundary: cannot demote to active, complete, or unknown status.
	for _, bad := range []string{"active", "complete", "nonexistent"} {
		if path, ok := DemotePath(planLC, "in_progress", bad); ok || len(path) != 0 {
			t.Fatalf("DemotePath(in_progress, %s) = (%v, %v), want (nil, false)", bad, path, ok)
		}
	}
}

func TestValidTerminalDemoteTargets(t *testing.T) {
	reqLC := &Lifecycle{
		ObjectType: KindRequirement,
		Statuses: []Status{
			{Value: "conceptual", Origin: true, Preliminary: true},
			{Value: "originated"},
			{Value: "proposed"},
			{Value: "active"},
			{Value: "complete", Terminal: true, WorkDone: true},
			{Value: "deferred", Terminal: true},
			{Value: "rejected", Terminal: true},
			{Value: "archived", Terminal: true, Archive: true},
		},
		PercentComplete: PercentCompleteConfig{
			DefaultByStatus: map[string]any{
				"conceptual": 0,
				"originated": 5,
				"proposed":   15,
				"active":     50,
				"complete":   100,
				"deferred":   0,
				"rejected":   0,
				"archived":   100,
			},
		},
	}

	got := ValidTerminalDemoteTargets(reqLC, "complete")
	want := []string{"active", "proposed", "originated"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ValidTerminalDemoteTargets(complete) = %v, want %v", got, want)
	}
	if empty := ValidTerminalDemoteTargets(nil, "complete"); len(empty) != 0 {
		t.Fatalf("expected nil/empty for nil lifecycle, got %v", empty)
	}
}
