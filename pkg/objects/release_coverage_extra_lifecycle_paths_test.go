package objects

import (
	"reflect"
	"testing"
)

func releaseLifecycleFixture() *Lifecycle {
	return &Lifecycle{
		Statuses: []Status{
			{Value: "draft", Origin: true},
			{Value: "planned"},
			{Value: "in_progress"},
			{Value: "review"},
			{Value: "complete", Terminal: true},
			{Value: "blocked"},
			{Value: "archived", Archive: true},
			{Value: ""},
		},
		Transitions: []Transition{
			{From: "draft", To: "planned", Manual: true},
			{From: "planned", To: "in_progress", Manual: true},
			{From: "in_progress", To: "review", Manual: true},
			{From: "review", To: "complete", Manual: true},
			{From: "review", To: "in_progress", Manual: true},
			{From: "in_progress", To: "planned", Manual: true, SideEffects: []TransitionSideEffect{{Clear: "assignee"}, {}}},
			{From: "planned", To: "draft", Manual: true},
			{From: "in_progress", To: "blocked", Auto: true},
			{From: "*", To: "archived", Manual: true},
			{From: "review", To: "", Manual: true},
			{From: "complete", To: "review", Manual: true},
		},
		PercentComplete: PercentCompleteConfig{
			DefaultByStatus: map[string]any{
				"draft":       0,
				"planned":     20,
				"in_progress": 50,
				"review":      80,
				"complete":    100,
			},
		},
	}
}

func TestReleaseCoverageExtraLifecycleTransitions(t *testing.T) {
	if len(PromoteTransitionTargets(nil, "draft")) != 0 || len(PromoteTransitionTargets(&Lifecycle{}, "")) != 0 {
		t.Fatal("nil lifecycle or empty status returned promote targets")
	}
	lc := releaseLifecycleFixture()
	targets := PromoteTransitionTargets(lc, "in_progress")
	for _, want := range []string{"review", "planned", "archived"} {
		if _, ok := targets[want]; !ok {
			t.Errorf("promote targets from in_progress missing %q: %v", want, targets)
		}
	}
	if _, ok := targets["blocked"]; ok {
		t.Errorf("auto-only transition was included: %v", targets)
	}
	if !TransitionIsAutoOnly(Transition{Auto: true}) || TransitionIsAutoOnly(Transition{Auto: true, Manual: true}) {
		t.Error("auto-only transition classification is incorrect")
	}

	if TransitionClearFields(nil, "a", "b") != nil || TransitionClearFields(lc, "", "planned") != nil || TransitionClearFields(lc, "planned", "") != nil {
		t.Error("invalid clear-field lookup returned fields")
	}
	if got := TransitionClearFields(lc, "in_progress", "planned"); !reflect.DeepEqual(got, []string{"assignee"}) {
		t.Errorf("clear fields = %v", got)
	}
	if got := TransitionClearFields(lc, "review", "blocked"); got != nil {
		t.Errorf("auto-only clear fields = %v", got)
	}
	if got := TransitionClearFields(lc, "draft", "complete"); got != nil {
		t.Errorf("missing transition clear fields = %v", got)
	}
	if got := lifecycleStatusMetaByValue(nil, "draft"); got.Value != "" {
		t.Errorf("nil lifecycle status = %+v", got)
	}
	if got := lifecycleStatusMetaByValue(lc, "missing"); got.Value != "" {
		t.Errorf("missing status = %+v", got)
	}
}

func TestReleaseCoverageExtraDemoteTargets(t *testing.T) {
	if DemoteTransitionTargets(nil, "review") != nil || DemoteTransitionTargets(&Lifecycle{}, "") != nil {
		t.Fatal("invalid demote input returned targets")
	}
	lc := releaseLifecycleFixture()
	got := DemoteTransitionTargets(lc, "review")
	if len(got) == 0 || got[0] != "in_progress" {
		t.Errorf("demote targets from review = %v", got)
	}
	for _, status := range got {
		if status == "complete" || status == "archived" {
			t.Errorf("demote targets include non-downward status %q: %v", status, got)
		}
	}

	legacy := &Lifecycle{
		Statuses:        lc.Statuses,
		PercentComplete: lc.PercentComplete,
	}
	legacyTargets := DemoteTransitionTargets(legacy, "review")
	if len(legacyTargets) < 2 {
		t.Errorf("legacy demote targets = %v", legacyTargets)
	}
	for i := 1; i < len(legacyTargets); i++ {
		if LifecycleProgressPercent(legacyTargets[i-1], legacy.PercentComplete) < LifecycleProgressPercent(legacyTargets[i], legacy.PercentComplete) {
			t.Errorf("legacy targets are not ordered nearest first: %v", legacyTargets)
		}
	}

	if ReachableDemoteTargets(nil, "review") != nil || ReachableDemoteTargets(lc, "") != nil {
		t.Fatal("invalid reachable demote input returned targets")
	}
	reachable := ReachableDemoteTargets(lc, "review")
	found := map[string]bool{}
	for _, status := range reachable {
		if found[status] {
			t.Errorf("duplicate reachable status %q in %v", status, reachable)
		}
		found[status] = true
	}
	if !found["in_progress"] || !found["planned"] {
		t.Errorf("reachable demote targets = %v", reachable)
	}

	if _, ok := DemotePath(nil, "review", "planned"); ok {
		t.Error("nil lifecycle produced a demote path")
	}
	if _, ok := DemotePath(lc, "review", " "); ok {
		t.Error("blank target produced a demote path")
	}
	if path, ok := DemotePath(lc, "review", " REVIEW "); !ok || path != nil {
		t.Errorf("same-status path = %v, %v", path, ok)
	}
	path, ok := DemotePath(lc, "review", "Planned")
	if !ok || len(path) == 0 || path[len(path)-1] != "planned" {
		t.Errorf("demote path to planned = %v, %v", path, ok)
	}
	if path, ok := DemotePath(lc, "draft", "complete"); ok {
		t.Errorf("upward demote path = %v", path)
	}

	if ValidTerminalDemoteTargets(nil, "complete") != nil || ValidTerminalDemoteTargets(lc, "") != nil {
		t.Fatal("invalid terminal demote input returned targets")
	}
	terminal := ValidTerminalDemoteTargets(lc, "complete")
	for _, status := range terminal {
		if status == "complete" || status == "archived" || status == "draft" || status == "" {
			t.Errorf("terminal demote targets include excluded status %q: %v", status, terminal)
		}
	}
	if len(terminal) == 0 || terminal[0] != "review" {
		t.Errorf("terminal demote targets = %v", terminal)
	}
}
