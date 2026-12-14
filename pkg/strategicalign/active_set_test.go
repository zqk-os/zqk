package strategicalign

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/zqk-os/zqk/pkg/objects"
)

func TestScoringGoalIDs_ActiveOnlyByDefault(t *testing.T) {
	goals := []GoalInfo{
		{ID: "GOAL-A", Status: objects.ObjectStatusActive, VisionRef: "VIS-1"},
		{ID: "GOAL-B", Status: objects.ObjectStatusProposed, VisionRef: "VIS-1"},
		{ID: "GOAL-C", Status: objects.ObjectStatusActive, VisionRef: "VIS-2"},
		{ID: "GOAL-D", Status: objects.ObjectStatusArchived, VisionRef: "VIS-1"},
	}
	got := ScoringGoalIDs(goals, Options{})
	assert.True(t, got["GOAL-A"])
	assert.True(t, got["GOAL-C"])
	assert.False(t, got["GOAL-B"])
	assert.False(t, got["GOAL-D"])
}

func TestScoringGoalIDs_VisionFilterAndIncludeInactive(t *testing.T) {
	goals := []GoalInfo{
		{ID: "GOAL-A", Status: objects.ObjectStatusActive, VisionRef: "VIS-1"},
		{ID: "GOAL-B", Status: objects.ObjectStatusDraft, VisionRef: "VIS-1"},
		{ID: "GOAL-C", Status: objects.ObjectStatusActive, VisionRef: "VIS-2"},
	}
	scoped := ScoringGoalIDs(goals, Options{VisionID: "VIS-1"})
	assert.True(t, scoped["GOAL-A"])
	assert.False(t, scoped["GOAL-B"])
	assert.False(t, scoped["GOAL-C"])

	all := ScoringGoalIDs(goals, Options{VisionID: "VIS-1", IncludeInactive: true})
	assert.True(t, all["GOAL-A"])
	assert.True(t, all["GOAL-B"])
	assert.False(t, all["GOAL-C"])
}

func TestClassifyRefs(t *testing.T) {
	scoring := map[string]bool{"GOAL-A": true}
	assert.Equal(t, WorkAligned, ClassifyRefs(map[string]bool{"GOAL-A": true}, scoring))
	assert.Equal(t, WorkParked, ClassifyRefs(map[string]bool{"GOAL-B": true}, scoring))
	assert.Equal(t, WorkGap, ClassifyRefs(nil, scoring))
	assert.Equal(t, WorkAligned, ClassifyRefs(map[string]bool{"GOAL-B": true, "GOAL-A": true}, scoring))
}

func TestActiveVisionID(t *testing.T) {
	assert.Equal(t, "", ActiveVisionID(nil))
	assert.Equal(t, "VIS-A", ActiveVisionID([]VisionInfo{
		{ID: "VIS-B", Status: objects.ObjectStatusDraft},
		{ID: "VIS-A", Status: objects.ObjectStatusActive},
		{ID: "VIS-C", Status: objects.ObjectStatusActive},
	}))
}

func TestDeactivateStatus(t *testing.T) {
	assert.Equal(t, objects.ObjectStatusProposed, DeactivateStatus(objects.KindGoal))
	assert.Equal(t, objects.ObjectStatusDraft, DeactivateStatus(objects.KindVision))
	assert.Equal(t, objects.ObjectStatusDraft, DeactivateStatus(objects.KindMission))
	assert.True(t, IsStrategicKind(objects.KindVision))
	assert.False(t, IsStrategicKind(objects.KindBacklogItem))
}
