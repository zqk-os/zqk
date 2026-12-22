package strategicalign

import (
	"reflect"
	"testing"

	"github.com/zqk-os/zqk/pkg/objects"
)

func TestVisionInfos_ConvertsObjectsUnlessAbsent(t *testing.T) {
	called := false
	load := func() []map[string]any {
		called = true
		return []map[string]any{
			{objects.FieldKeyID: "VIS-001", objects.FieldKeyStatus: "active"},
			{objects.FieldKeyID: 7, objects.FieldKeyStatus: "draft"},
		}
	}
	if got := VisionInfos(true, load); len(got) != 0 || called {
		t.Errorf("absent visions = %v, loader called = %v", got, called)
	}
	got := VisionInfos(false, load)
	want := []VisionInfo{{ID: "VIS-001", Status: "active"}, {ID: "", Status: "draft"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("VisionInfos = %#v, want %#v", got, want)
	}
}

func TestStrategicAlignment_FiltersAndStatuses(t *testing.T) {
	visions := []VisionInfo{
		{ID: "VIS-009", Status: "active"},
		{ID: " ", Status: "active"},
		{ID: "VIS-002", Status: " Active "},
		{ID: "VIS-001", Status: "draft"},
	}
	if got := ActiveVisionID(visions); got != "VIS-002" {
		t.Errorf("ActiveVisionID = %q, want VIS-002", got)
	}
	if got := ActiveVisionID([]VisionInfo{{ID: "VIS-001", Status: "draft"}}); got != "" {
		t.Errorf("ActiveVisionID without active vision = %q", got)
	}

	goals := []GoalInfo{
		{ID: "GOAL-001", Status: "active", VisionRef: "VIS-002"},
		{ID: "GOAL-002", Status: "proposed", VisionRef: "VIS-002"},
		{ID: "GOAL-003", Status: "active", VisionRef: "VIS-009"},
		{ID: "GOAL-004", Status: "archived", VisionRef: "VIS-002"},
		{ID: " ", Status: "active"},
	}
	scoped := ScoringGoalIDs(goals, Options{VisionID: " VIS-002 "})
	if !reflect.DeepEqual(scoped, map[string]bool{"GOAL-001": true}) {
		t.Errorf("vision-scoped goals = %v", scoped)
	}
	scopedInactive := ScoringGoalIDs(goals, Options{VisionID: "VIS-002", IncludeInactive: true})
	if !reflect.DeepEqual(scopedInactive, map[string]bool{"GOAL-001": true, "GOAL-002": true}) {
		t.Errorf("vision-scoped goals including inactive = %v", scopedInactive)
	}
	all := ScoringGoalIDs(goals, Options{IncludeInactive: true})
	if !reflect.DeepEqual(all, map[string]bool{"GOAL-001": true, "GOAL-002": true, "GOAL-003": true}) {
		t.Errorf("goals including inactive = %v", all)
	}

	inactive := InactiveGoalIDs(goals, scoped)
	if !reflect.DeepEqual(inactive, map[string]bool{"GOAL-002": true, "GOAL-003": true}) {
		t.Errorf("inactive goals = %v", inactive)
	}

	if ClassifyRefs(nil, scoped) != WorkGap {
		t.Error("work without goal refs should be a gap")
	}
	if ClassifyRefs(map[string]bool{"GOAL-001": true}, scoped) != WorkAligned {
		t.Error("work referencing a scoring goal should be aligned")
	}
	if ClassifyRefs(map[string]bool{"GOAL-002": true}, scoped) != WorkParked {
		t.Error("work referencing only inactive goals should be parked")
	}

	for _, kind := range []string{objects.KindVision, " mission ", objects.KindGoal} {
		if !IsStrategicKind(kind) {
			t.Errorf("%q should be strategic", kind)
		}
	}
	if IsStrategicKind(objects.KindBacklogItem) {
		t.Error("backlog item should not be strategic")
	}
	if got := DeactivateStatus(objects.KindGoal); got != objects.ObjectStatusProposed {
		t.Errorf("goal deactivate status = %q", got)
	}
	if got := DeactivateStatus(objects.KindVision); got != objects.ObjectStatusDraft {
		t.Errorf("vision deactivate status = %q", got)
	}
	if got := ActivateStatus(); got != objects.ObjectStatusActive {
		t.Errorf("activate status = %q", got)
	}
}
